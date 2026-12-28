package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	copilotdriver "github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func pinAskLauncherCopilotPlatform(t *testing.T, platform string) {
	t.Helper()
	prior := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = prior })
	resolveAskLauncher = func(seat, model, effort string, getenv func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
		launcher, resolvedModel, resolvedEffort, err := prior(seat, model, effort, getenv, stderr)
		if err != nil || seat != "copilot" {
			return launcher, resolvedModel, resolvedEffort, err
		}
		return copilotdriver.New(copilotdriver.Config{Stderr: stderr, Platform: platform}), resolvedModel, resolvedEffort, nil
	}
}

func withSeatMeasurement(t *testing.T, seat, installed string) {
	t.Helper()
	orig := seatMeasurements[seat]
	m := orig
	m.measurement = func(string) (string, string, string) { return "1.2.3", "2026-10-01", "darwin/arm64" }
	m.installed = func(func(string) string) string { return installed }
	seatMeasurements[seat] = m
	t.Cleanup(func() { seatMeasurements[seat] = orig })
}

func TestSeatEvidencePinMatch(t *testing.T) {
	for _, c := range []struct {
		installed string
		want      string
	}{{"1.2.3", "true"}, {"1.2.4", "false"}, {"", "null"}} {
		withSeatMeasurement(t, "codex", c.installed)
		b, _ := json.Marshal(evidenceFor("codex"))
		got := string(b)
		if !strings.Contains(got, `"pin_match":`+c.want) || !strings.Contains(got, `"cli_version_measured":"1.2.3"`) ||
			!strings.Contains(got, `"measured_on":"2026-10-01"`) || !strings.Contains(got, `"platform":"`+runtime.GOOS+"/"+runtime.GOARCH+`"`) {
			t.Fatalf("installed %q: %s", c.installed, got)
		}
		if c.installed == "" && !strings.Contains(got, `"cli_version_installed":null`) {
			t.Fatalf("unknown install not null: %s", got)
		}
	}
	if evidenceFor("no-such-seat") != nil {
		t.Fatal("an unknown seat invented evidence")
	}
}

func TestCopilotSeatEvidenceUsesItsMeasuredVersion(t *testing.T) {
	withSeatMeasurement(t, "copilot", "1.2.3")
	got := evidenceFor("copilot")
	if got == nil || got.CLIVersionMeasured != "1.2.3" || got.CLIVersionInstalled == nil || *got.CLIVersionInstalled != "1.2.3" || got.PinMatch == nil || !*got.PinMatch {
		t.Fatalf("copilot evidence = %+v", got)
	}
}

func TestGeminiSeatEvidenceUsesProvidedGetter(t *testing.T) {
	orig := seatMeasurements["gemini"]
	m := orig
	m.measurement = func(string) (string, string, string) { return "1.2.3", "2026-10-01", "darwin/arm64" }
	m.installed = func(getenv func(string) string) string {
		if getenv("test-gemini-bin") == "bound" {
			return "1.2.3"
		}
		return "wrong-binary"
	}
	seatMeasurements["gemini"] = m
	t.Cleanup(func() { seatMeasurements["gemini"] = orig })

	doc := buildSeatsWhyDocWith(func(key string) string {
		if key == "test-gemini-bin" {
			return "bound"
		}
		return ""
	})
	for _, entry := range doc.Entries {
		if entry.Seat != "gemini" {
			continue
		}
		if entry.Evidence == nil || entry.Evidence.CLIVersionInstalled == nil || *entry.Evidence.CLIVersionInstalled != "1.2.3" || entry.Evidence.PinMatch == nil || !*entry.Evidence.PinMatch {
			t.Fatalf("gemini evidence = %+v, want the injected getter's bound binary", entry.Evidence)
		}
		return
	}
	t.Fatal("Gemini did not appear in help seats evidence")
}

func TestHelpSeatsWhy_GeminiLinuxMeasurementMetadata(t *testing.T) {
	orig := seatMeasurements["gemini"]
	m := orig
	version, date, _ := gemini.MeasurementFor("linux")
	m.measurement = func(string) (string, string, string) { return gemini.MeasurementFor("linux") }
	m.installed = func(func(string) string) string { return version }
	seatMeasurements["gemini"] = m
	t.Cleanup(func() { seatMeasurements["gemini"] = orig })

	raw, err := json.Marshal(buildSeatsWhyDocWith(func(string) string { return "" }))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"measured_platform":"linux/amd64"`,
		`"cli_version_measured":"` + version + `"`,
		`"measured_on":"` + date + `"`,
		`"pin_match":true`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("Linux Gemini JSON metadata omits %s: %s", want, raw)
		}
	}
}

func TestHelpSeatsWhy_ClaudeWindowsMeasurementDrivesEvidenceAndDrift(t *testing.T) {
	orig := seatMeasurements["claude"]
	m := orig
	m.installed = func(func(string) string) string { return "2.1.345" }
	seatMeasurements["claude"] = m
	t.Cleanup(func() { seatMeasurements["claude"] = orig })

	wantPlatform := "windows/unknown"
	if runtime.GOOS == "windows" {
		wantPlatform = runtime.GOOS + "/" + runtime.GOARCH
	}
	ev := evidenceForWith("claude", func(string) string { return "" }, "windows")
	if ev == nil || ev.Platform != wantPlatform || ev.MeasuredPlatform != "windows/amd64" ||
		ev.CLIVersionMeasured != "2.1.345" || ev.MeasuredOn != "2026-12-19" ||
		ev.PinMatch == nil || !*ev.PinMatch {
		t.Fatalf("Windows Claude evidence = %+v", ev)
	}
	installed, _, _ := claude.Measurement()
	note := seatVersionDriftNoteFor("claude", "windows", installed)
	if !strings.Contains(note, "measured claude CLI 2.1.345") || strings.Contains(note, "measured claude CLI "+installed+";") {
		t.Fatalf("Windows Claude drift note used the wrong pin: %q", note)
	}
}

func TestEvidencePlatformAlwaysHasOSArchOrUnknown(t *testing.T) {
	if got, want := evidencePlatform(runtime.GOOS), runtime.GOOS+"/"+runtime.GOARCH; got != want {
		t.Fatalf("host evidence platform = %q, want %q", got, want)
	}
	other := "windows"
	if runtime.GOOS == other {
		other = "darwin"
	}
	if got, want := evidencePlatform(other), other+"/unknown"; got != want {
		t.Fatalf("non-host evidence platform = %q, want %q", got, want)
	}
}

func TestHelpSeatsWhy_ClaudeWindowsEvidenceMatchesSchemaDateShape(t *testing.T) {
	ev := evidenceForWith("claude", func(string) string { return "" }, "windows")
	if ev == nil {
		t.Fatal("Windows Claude evidence is absent")
	}
	raw, err := os.ReadFile("../../schemas/help-seats-why.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Defs struct {
			Evidence struct {
				Properties struct {
					MeasuredOn struct {
						Pattern string `json:"pattern"`
					} `json:"measured_on"`
				} `json:"properties"`
			} `json:"evidence"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	datePattern, err := regexp.Compile(schema.Defs.Evidence.Properties.MeasuredOn.Pattern)
	if err != nil {
		t.Fatalf("compile measured_on schema pattern: %v", err)
	}
	if !datePattern.MatchString(ev.MeasuredOn) {
		t.Fatalf("Windows evidence measured_on %q fails schema pattern %q", ev.MeasuredOn, datePattern)
	}
	for name, value := range map[string]string{"platform": ev.Platform, "measured_platform": ev.MeasuredPlatform} {
		if !strings.Contains(value, "/") {
			t.Errorf("Windows evidence %s = %q, want documented OS/arch shape", name, value)
		}
	}
}

func TestHelpSeatsListsCopilotOnHumanAndWhyJSONSurfaces(t *testing.T) {
	withSeatMeasurement(t, "copilot", "1.0.121")
	human := renderedHelp(t, "seats")
	for _, want := range []string{"\ncopilot\n", "  verbs     ask\n", "  model     auto\n", "  limits    "} {
		if !strings.Contains(human, want) {
			t.Errorf("human seat help omits %q:\n%s", want, human)
		}
	}
	doc := runSeatsWhyJSON(t)
	entries := 0
	for _, entry := range doc.Entries {
		if entry.Seat != "copilot" {
			continue
		}
		entries++
		if entry.Evidence == nil || entry.Evidence.CLIVersionMeasured != "1.2.3" {
			t.Errorf("copilot %s lacks measured version evidence: %+v", entry.Slat, entry.Evidence)
		}
		if entry.Summary == "" || entry.How == "" {
			t.Errorf("copilot %s lacks fence words: %+v", entry.Slat, entry)
		}
	}
	if entries != len(fence.AllSlats) {
		t.Errorf("copilot why JSON entries = %d, want %d", entries, len(fence.AllSlats))
	}
}

func TestHelpSeatsWhy_CopilotPinnedFenceWordsReachHumanAndJSON(t *testing.T) {
	binDir := t.TempDir()
	fakecli.Install(t, binDir, "copilot", fakecli.Config{Stdout: "GitHub Copilot CLI 1.0.121.\n"})
	t.Setenv("PATH", binDir)
	for _, platform := range []string{"darwin", "linux"} {
		t.Run(platform, func(t *testing.T) { checkCopilotPinnedFenceWords(t, platform) })
	}
}

func checkCopilotPinnedFenceWords(t *testing.T, platform string) {
	pinAskLauncherCopilotPlatform(t, platform)

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHelp([]string{"seats", "--why"}, stdout, stderr); got != exitOK {
		t.Fatalf("human --why exit = %d, stderr=%q", got, readFile(t, stderr.Name()))
	}
	human := readFile(t, stdout.Name())
	if want := "limits writes: its own folder · reads: your project · ledger: none · net: blocked · services: blocked · secrets: withheld"; !strings.Contains(flatText(strings.ReplaceAll(human, "\n", " · ")), flatText(want)) {
		t.Fatalf("human --why omitted pinned Copilot fence words %q:\n%s", want, human)
	}

	doc := runSeatsWhyJSON(t)
	for _, slat := range fence.AllSlats {
		entry, ok := jsonEntry(doc, "copilot", slat)
		if !ok {
			t.Errorf("JSON has no Copilot %s entry", slat)
			continue
		}
		if entry.Enforcement != "enforced" || entry.Class != "" || entry.Summary == "" || entry.How == "" {
			t.Errorf("JSON Copilot %s = %+v, want enforced public words", slat, entry)
		}
	}
	for _, name := range []fence.SubClaimName{fence.SubNetLocal, fence.SubNetMediated} {
		sub, ok := jsonSubClaim(doc, "copilot", fence.SlatNet, name)
		if !ok || sub.Enforcement != "enforced" || sub.EnforcedBy != "peer" || sub.Class != "" {
			t.Errorf("JSON Copilot net/%s = %+v (present=%v), want enforced peer sub-claim", name, sub, ok)
		}
	}
}

func TestHelpSeatsWhy_CopilotWindowsAskReadsEnforced(t *testing.T) {
	binDir := t.TempDir()
	fakecli.Install(t, binDir, "copilot", fakecli.Config{Stdout: "GitHub Copilot CLI 1.0.121.\n"})
	t.Setenv("PATH", binDir)
	pinAskLauncherCopilotPlatform(t, "windows")

	doc := runSeatsWhyJSON(t)
	for _, slat := range fence.AllSlats {
		entry, ok := jsonEntry(doc, "copilot", slat)
		if !ok || entry.Enforcement != "enforced" || entry.Class != "" || entry.Summary == "" || entry.How == "" {
			t.Errorf("JSON Copilot %s = %+v (present=%v), want enforced words", slat, entry, ok)
		}
	}
}

func TestSeatsWhyDocCarriesVersionAndEvidence(t *testing.T) {
	for seat := range seatMeasurements {
		withSeatMeasurement(t, seat, "1.2.3")
	}
	doc := buildSeatsWhyDoc()
	if doc.SchemaVersion != seatsWhySchemaVersion {
		t.Fatalf("schema_version %q", doc.SchemaVersion)
	}
	for _, e := range doc.Entries {
		if e.Evidence == nil || e.Evidence.PinMatch == nil || !*e.Evidence.PinMatch {
			t.Fatalf("%s/%s has no structured evidence", e.Seat, e.Slat)
		}
	}
	raw, err := os.ReadFile("../../schemas/help-seats-why.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties struct {
			SchemaVersion struct {
				Examples []string `json:"examples"`
			} `json:"schema_version"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	if ex := schema.Properties.SchemaVersion.Examples; len(ex) != 1 || ex[0] != seatsWhySchemaVersion {
		t.Fatalf("schema file version %v, Go emits %q", ex, seatsWhySchemaVersion)
	}
}

func TestHelpSeatsWhy_CodexVersionDriftNoteMatchesDoctor(t *testing.T) {
	measured, _, _ := codex.MeasurementFor(runtime.GOOS)
	binDir := t.TempDir()
	fakecli.Install(t, binDir, "codex", fakecli.Config{Stdout: "codex-cli 0.1.0\n"})
	t.Setenv("PATH", binDir)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("APPDATA", "")
	t.Setenv("USERPROFILE", home)
	want := codex.CheckCodexVersionFor("codex-cli 0.1.0", runtime.GOOS).DriftMessage()
	if !strings.Contains(want, codex.ClaimsEffect(runtime.GOOS)) {
		t.Fatalf("fixture is not exercising drift against measured %s: %q", measured, want)
	}

	without := renderedHelp(t, "seats")
	if strings.Contains(without, want) {
		t.Fatalf("version drift note must be --why-gated, not printed unconditionally:\n%s", without)
	}

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHelp([]string{"seats", "--why"}, stdout, stderr); got != exitOK {
		t.Fatalf("human --why exit = %d, stderr=%q", got, readFile(t, stderr.Name()))
	}
	with := readFile(t, stdout.Name())
	if !strings.Contains(with, "  version   "+want+"\n") {
		t.Fatalf("human --why omitted the codex version-drift note %q:\n%s", want, with)
	}
	if idx := strings.Index(with, "codex\n"); idx < 0 || !strings.Contains(with[idx:], "  limits    ") {
		t.Fatalf("drift note did not land under the codex seat block:\n%s", with)
	}
}

func TestHelpSeatsWhy_GeminiMeasuredPlatformMatchesHostGOOS(t *testing.T) {
	wantV, wantD, wantP := gemini.MeasurementFor(runtime.GOOS)
	doc := runSeatsWhyJSON(t)
	for _, entry := range doc.Entries {
		if entry.Seat != "gemini" {
			continue
		}
		if entry.Evidence == nil {
			t.Fatalf("gemini %s missing evidence in help seats --why --json", entry.Slat)
		}
		if entry.Evidence.MeasuredPlatform != wantP || entry.Evidence.CLIVersionMeasured != wantV || entry.Evidence.MeasuredOn != wantD {
			t.Fatalf("gemini %s evidence = (%q, %q, %q), want (%q, %q, %q)",
				entry.Slat, entry.Evidence.MeasuredPlatform, entry.Evidence.CLIVersionMeasured, entry.Evidence.MeasuredOn,
				wantP, wantV, wantD)
		}
		return
	}
	t.Fatal("gemini did not appear in help seats --why --json")
}

func TestHelpSeatsSaysWhatThePolicyAdds(t *testing.T) {
	withSeatMeasurement(t, "copilot", "1.0.121")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if out := renderedHelp(t, "seats"); strings.Contains(out, "policy.yaml") {
		t.Fatalf("no policy, but help names one:\n%s", out)
	}
	dir, err := role.Dir(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{
		"read: worktree\nwrite: worktree\nweb: off\nnet: none\nservices: none\nledger: write\nsecrets: anything\n": "read=worktree",
		"read: nonsense\n": "Nothing starts until policy.yaml is fixed",
	} {
		if err := os.WriteFile(filepath.Join(dir, "policy.yaml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if out := renderedHelp(t, "seats"); !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}
