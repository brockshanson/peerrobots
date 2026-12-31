package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/denygate"
	"github.com/peerrobots/peerrobots/internal/peer/doctor"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/pricing"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
	"github.com/peerrobots/peerrobots/internal/peer/setup"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

var doctorFixtureNow = time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC)

func signedInDriverPreflight(context.Context, *driver.Engagement) error { return nil }

func doctorFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA", "CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		t.Setenv(k, root)
	}
	t.Setenv("PATH", root)
	t.Setenv("PEER_AGY_BIN", "")
	for _, k := range []string{"PEER_MODEL_GEMINI", "GEMINI_MODEL"} {
		t.Setenv(k, "")
	}
	pinDoctorGeminiHost(t, runtime.GOOS, gemini.FenceCheck{Verified: true})
	pinDoctorGeminiSignIn(t, func(context.Context, string, string) error { return nil })
	pinDoctorNow(t, doctorFixtureNow)
	return root
}
func TestDoctorReportsTheLinuxSetupItWasGiven(t *testing.T) {
	root := doctorFixtureWithSandbox(t)
	old := doctorLinuxSetup
	t.Cleanup(func() { doctorLinuxSetup = old })
	pinDoctorGeminiHost(t, "linux", gemini.FenceCheck{Verified: true})
	doctorFake(t, root, "claude", `case "$*" in "--version") echo '2.1.1 (Claude Code)';; "auth status") echo '{"loggedIn":true,"authMethod":"claude.ai"}';; *) exit 99;; esac`)
	for missing, want := range map[string]string{"": "ready", "socat": "not ready"} {
		doctorLinuxSetup = func() setup.AppArmorEnv {
			e := setup.DefaultAppArmorEnv("linux")
			e.Root = root
			e.LookPath = func(name string) (string, error) {
				if name == missing {
					return "", exec.ErrNotFound
				}
				return filepath.Join(root, name), nil
			}
			return e
		}
		if s := collectDoctor().Seats[2]; s.Seat != "claude" || s.Status != want {
			t.Errorf("missing %q: %+v", missing, s)
		}
	}
}
func doctorFixtureWithSandbox(t *testing.T) string {
	t.Helper()
	root := doctorFixture(t)
	if runtime.GOOS == "linux" {
		doctorFake(t, root, "bwrap", "exit 0")
		doctorFake(t, root, "socat", "exit 0")
	}
	return root
}
func pinDoctorGeminiSignIn(t *testing.T, preflight func(context.Context, string, string) error) {
	t.Helper()
	old := doctorGeminiSignIn
	doctorGeminiSignIn = preflight
	t.Cleanup(func() { doctorGeminiSignIn = old })
}
func pinDoctorGeminiHost(t *testing.T, platform string, check gemini.FenceCheck) {
	t.Helper()
	oldFence, oldPlatform := doctorGeminiFence, doctorPlatform
	doctorGeminiFence = func(string) gemini.FenceCheck { return check }
	doctorPlatform = platform
	t.Cleanup(func() { doctorGeminiFence, doctorPlatform = oldFence, oldPlatform })
}
func pinDoctorNow(t *testing.T, now time.Time) {
	t.Helper()
	old := doctorNow
	doctorNow = func() time.Time { return now }
	t.Cleanup(func() { doctorNow = old })
}
func pinDoctorWSLInfo(t *testing.T, info wsl.Info) {
	t.Helper()
	old := doctorWSLInfo
	doctorWSLInfo = func() wsl.Info { return info }
	t.Cleanup(func() { doctorWSLInfo = old })
}
func doctorFake(t *testing.T, root, name, body string) string {
	t.Helper()
	return fakecli.Install(t, root, name, doctorFakeConfig(t, body))
}

var doctorFakeCase = regexp.MustCompile(`(?s)(?:"([^"]*)"|\*)\)\s*(.*?);;`)

func doctorFakeConfig(t *testing.T, body string) fakecli.Config {
	t.Helper()
	body = strings.TrimSpace(body)
	cfg := fakecli.Config{}
	if !strings.HasPrefix(body, "case ") {
		cfg.ExitCode = doctorFakeExit(body)
		return cfg
	}
	for _, match := range doctorFakeCase.FindAllStringSubmatch(body, -1) {
		pattern, command := match[1], match[2]
		response := fakecli.Response{Args: strings.Fields(pattern), ExactArgs: true, ExitCode: doctorFakeExit(command)}
		if text, stderr, ok := doctorFakeOutput(command); ok {
			if stderr {
				response.Stderr = text
			} else {
				response.Stdout = text
			}
		}
		if env, text, ok := doctorFakeWrite(command); ok {
			response.WriteEnv, response.WriteText = env, text
		}
		if strings.HasPrefix(strings.TrimSpace(match[0]), "*)") {
			cfg.ExitCode = response.ExitCode
			if response.Stdout != "" || response.Stderr != "" {
				cfg.Stdout, cfg.Stderr = response.Stdout, response.Stderr
			}
			continue
		}
		cfg.Responses = append(cfg.Responses, response)
	}
	if len(cfg.Responses) == 0 && cfg.ExitCode == 0 {
		t.Fatalf("doctor fake did not recognize fixture body %q", body)
	}
	return cfg
}

func doctorFakeExit(command string) int {
	match := regexp.MustCompile(`(?:^|[;\s])exit\s+([0-9]+)`).FindStringSubmatch(command)
	if len(match) == 0 {
		return 0
	}
	code, err := strconv.Atoi(match[1])
	if err != nil {
		return 99
	}
	return code
}

func doctorFakeOutput(command string) (text string, stderr, ok bool) {
	echo := regexp.MustCompile(`echo\s+'([^']*)'(\s+>&2)?`).FindStringSubmatch(command)
	if len(echo) > 0 {
		return echo[1] + "\n", echo[2] != "", true
	}
	printf := regexp.MustCompile(`printf\s+'([^']*)'`).FindStringSubmatch(command)
	if len(printf) > 0 {
		return strings.NewReplacer(`\n`, "\n", `\t`, "\t").Replace(printf[1]), false, true
	}
	return "", false, false
}

func doctorFakeWrite(command string) (env, text string, ok bool) {
	match := regexp.MustCompile(`(?:printf\s+([^\s;]+)|echo\s+([^\s;]+))\s+>\s+"?\$([A-Z0-9_]+)"?`).FindStringSubmatch(command)
	if len(match) == 0 {
		return "", "", false
	}
	if match[1] != "" {
		return match[3], match[1], true
	}
	return match[3], match[2] + "\n", true
}
func doctorReadyCodex(t *testing.T, root, name string) string {
	return doctorFake(t, root, name, `case "$*" in
"--version") echo 'codex-cli 0.154.0';;
"login status") echo 'Logged in using ChatGPT' >&2;;
*) echo 'MODEL CALL FORBIDDEN' >&2; exit 99;;
esac
`)
}
func doctorRun(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, err bytes.Buffer
	code := runDoctor(args, &out, &err)
	return code, out.String(), err.String()
}

func doctorDriftVersion() (pin, installed string) {
	pin = gemini.CheckAgyVersion("").Pin
	return pin, pin + "-doctor-drift"
}

func doctorNode(t *testing.T) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	return node
}

func validateDoctorJSONSchema(t *testing.T, node, raw string) {
	t.Helper()
	script := `
const fs = require('fs');
const Ajv = require('ajv/dist/2020');
const schema = JSON.parse(fs.readFileSync('schemas/doctor.v1.json'));
if (schema.$comment !== 'schema-version: 1.8.0') throw Error('version marker');
const validate = new Ajv({strict: true}).compile(schema);
const report = JSON.parse(fs.readFileSync(0, 'utf8'));
if (!validate(report)) throw Error(JSON.stringify(validate.errors));
if (!Array.isArray(report.peer_warnings)) throw Error('peer_warnings is not an array');
report.peer_warnings.push({surface: 'Codex MCP', config_path: '/old/config.toml', executable: '/old/peer', version: 'v1.2.3', cli_executable: '/new/peer', cli_version: 'v2.0.0', comparison: 'older', reason: ''});
if (!validate(report)) throw Error('registered peer warning rejected');
report.peer_warnings[0].version = 'development';
if (validate(report)) throw Error('unparseable warning version accepted');
report.peer_warnings[0].version = '';
report.peer_warnings[0].comparison = 'incomparable';
report.peer_warnings[0].reason = 'version probe failed';
report.peer_warnings[0].cli_version = 'development';
report.peer_warnings[0].cli_executable = '';
if (!validate(report)) throw Error('unverified registration rejected');
delete report.peer_warnings[0].cli_executable;
if (validate(report)) throw Error('warning without CLI path accepted');
report.peer_warnings = [];
delete report.peer_warnings;
if (!validate(report)) throw Error('optional peer_warnings rejected');
report.peer_warnings = [];
report.seats.push({...report.seats[0], seat: 'fourth-seat', status: 'not installed', fix: 'peer help install'});
if (!validate(report)) throw Error('open seat name rejected');
report.seats.at(-1).seat = 'Fourth';
if (validate(report)) throw Error('invalid seat name accepted');
report.seats.at(-1).seat = 'fourth-seat';
report.seats.at(-1).fix = '';
if (validate(report)) throw Error('nonready fix accepted');
report.seats.at(-1).fix = 'peer help install';
report.seats.at(-1).status = 'not ready';
if (!validate(report)) throw Error('not ready status rejected');
for (const field of ['warning', 'honor_reason', 'caveat', 'source']) {
  const value = report.seats.at(-1)[field];
  delete report.seats.at(-1)[field];
  if (validate(report)) throw Error('missing ' + field + ' accepted');
  report.seats.at(-1)[field] = value;
}
report.seats.at(-1).honor_reason = 'invented';
if (validate(report)) throw Error('unknown honor reason accepted');
report.seats.at(-1).honor_reason = '';
report.seats.at(-1).warning = 'model warning';
if (!validate(report)) throw Error('model warning rejected');
report.seats.at(-1).warning = 'fence limits count as not enforced';
if (validate(report)) throw Error('fence warning without honor reason accepted');
report.seats.at(-1).warning = '';
delete report.start_deny_gate;
if (validate(report)) throw Error('missing start_deny_gate accepted');
`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = "../.."
	cmd.Stdin = strings.NewReader(raw)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("schema validation: %v %s", err, b)
	}
}

func TestDoctorStatesAndExit(t *testing.T) {
	root := doctorFixtureWithSandbox(t)
	code, out, stderr := doctorRun(t, "--json")
	if code != 8 || stderr != "" {
		t.Fatalf("empty installation: %d %q", code, stderr)
	}
	var r doctorReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	for _, s := range r.Seats {
		if s.Status != "not installed" || s.Fix == "" {
			t.Fatalf("absent seat: %+v", s)
		}
	}
	doctorReadyCodex(t, root, "codex")
	if code, _, _ := doctorRun(t); code != 0 {
		t.Fatalf("ready installed seat with optional seats absent: %d", code)
	}
	doctorFake(t, root, "claude", `case "$*" in
"--version") echo '2.1.1 (Claude Code)';;
"auth status") echo '{"loggedIn":false,"authMethod":"none","secret":"DO_NOT_PRINT"}'; exit 1;;
*) exit 99;; esac
`)
	code, out, stderr = doctorRun(t)
	if code != 8 || stderr != "" || !strings.Contains(flatText(out), "claude signed out 2.1.1") || !strings.Contains(out, "claude  "+doctorAuthFix(fakecli.Path(root, "claude"), "auth", "login")) || strings.Contains(out, "DO_NOT_PRINT") {
		t.Fatalf("signed-out seat: %d %q %q", code, out, stderr)
	}
	doctorFake(t, root, "claude", `case "$*" in
"--version") echo '2.1.1 (Claude Code)';;
"auth status") echo '{"loggedIn":true,"authMethod":"claude.ai","email":"DO_NOT_PRINT"}';;
*) exit 99;; esac
`)
	if code, out, stderr = doctorRun(t); code != 0 || strings.Contains(out, "DO_NOT_PRINT") || stderr != "" {
		t.Fatalf("OAuth ready: %d %q %q", code, out, stderr)
	}
	doctorFake(t, root, "codex", `case "$*" in "--version") echo 'codex-cli 0.154.0';; "login status") echo 'Not logged in' >&2; exit 1;; *) exit 99;; esac`)
	if code, out, _ = doctorRun(t); code != 8 || !strings.Contains(out, "codex    signed out") {
		t.Fatalf("codex signed out: %d %q", code, out)
	}
}

func TestDoctorCopilotWireAndHumanOutput(t *testing.T) {
	old := collectDoctorFn
	collectDoctorFn = func() doctorReport {
		return doctorReport{
			Schema: "doctor.v1",
			Ready:  true,
			Seats: []doctorSeat{{
				Seat:       "copilot",
				Status:     "ready",
				Executable: "/opt/copilot",
				Version:    "1.0.121",
				Note:       "copilot 1.0.121 matches the measured version",
				Caveat:     "local evidence only; token validity unchecked",
			}},
		}
	}
	t.Cleanup(func() { collectDoctorFn = old })

	code, raw, stderr := doctorRun(t, "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("JSON exit=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{`"seat":"copilot"`, `"status":"ready"`, `"version":"1.0.121"`, `"fix":""`, `"caveat":"local evidence only; token validity unchecked"`} {
		if !strings.Contains(raw, want) {
			t.Errorf("doctor JSON missing %s: %s", want, raw)
		}
	}

	code, text, stderr := doctorRun(t)
	if code != exitOK || stderr != "" || !strings.Contains(flatText(text), "copilot ready 1.0.121 1.0.121") || strings.Contains(text, "NOT ENFORCED") {
		t.Fatalf("human Copilot doctor output: exit=%d stderr=%q stdout=%q", code, stderr, text)
	}
}

func TestDoctorRendersWSLPlatformDetail(t *testing.T) {
	old := collectDoctorFn
	collectDoctorFn = func() doctorReport {
		return doctorReport{
			Schema:       "doctor.v1",
			Ready:        true,
			Platform:     "WSL2 (distro Ubuntu)",
			PlatformNote: "Peer masks /run/WSL; Codex remains a caveat.",
		}
	}
	t.Cleanup(func() { collectDoctorFn = old })
	code, text, stderr := doctorRun(t)
	want := "\nNOTES\nwsl  Peer masks /run/WSL; Codex remains a caveat.\n"
	if code != exitOK || stderr != "" || !strings.HasSuffix(text, want) {
		t.Fatalf("WSL doctor output: exit=%d stderr=%q text=%q", code, stderr, text)
	}
}

func TestDoctorOlderRegisteredPeerWarningRendersOnJSONAndHumanSurfaces(t *testing.T) {
	old := collectDoctorFn
	collectDoctorFn = func() doctorReport {
		return doctorReport{
			Schema: "doctor.v1",
			Ready:  true,
			Seats:  []doctorSeat{{Seat: "codex", Status: "ready"}},
			PeerWarnings: []doctor.PeerWarning{{
				Surface:       "Codex MCP",
				ConfigPath:    "/Users/example/.codex/config.toml",
				Executable:    "/Users/example/bin/peer-old",
				Version:       "v1.2.3",
				CLIExecutable: "/Users/example/bin/peer",
				CLIVersion:    "v2.0.0",
				Comparison:    "older",
			}},
		}
	}
	t.Cleanup(func() { collectDoctorFn = old })

	code, raw, stderr := doctorRun(t, "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("JSON exit=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{
		`"peer_warnings":[{`, `"surface":"Codex MCP"`, `"config_path":"/Users/example/.codex/config.toml"`,
		`"executable":"/Users/example/bin/peer-old"`, `"version":"v1.2.3"`,
		`"cli_executable":"/Users/example/bin/peer"`, `"cli_version":"v2.0.0"`, `"comparison":"older"`,
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("doctor JSON omitted %s: %s", want, raw)
		}
	}

	code, text, stderr := doctorRun(t)
	wantHuman := "Codex MCP runs peer v1.2.3, older than this one (v2.0.0): /Users/example/.codex/config.toml"
	if code != exitOK || stderr != "" || !strings.Contains(flatText(text), wantHuman) {
		t.Fatalf("human peer warning: exit=%d stderr=%q stdout=%q", code, stderr, text)
	}
}

func TestDoctorUnverifiedRegisteredPeerRendersOnJSONAndHumanSurfaces(t *testing.T) {
	old := collectDoctorFn
	collectDoctorFn = func() doctorReport {
		return doctorReport{
			Schema: "doctor.v1", Ready: true, Seats: []doctorSeat{{Seat: "codex", Status: "ready"}}, RateNotices: []pricing.RateNotice{},
			StartDenyGate: denygate.Status{ListPath: "/Users/example/.peerrobots/deny-starts", Valid: true},
			PeerWarnings: []doctor.PeerWarning{{
				Surface: "Codex MCP", ConfigPath: "/Users/example/.codex/config.toml", Executable: "peer",
				Comparison: "incomparable", Reason: "the registered peer command could not be resolved on PATH",
			}},
		}
	}
	t.Cleanup(func() { collectDoctorFn = old })

	code, raw, stderr := doctorRun(t, "--json")
	if code != exitOK || stderr != "" || !strings.Contains(raw, `"comparison":"incomparable"`) || !strings.Contains(raw, `"reason":"the registered peer command could not be resolved on PATH"`) {
		t.Fatalf("JSON unverified warning: exit=%d stderr=%q stdout=%q", code, stderr, raw)
	}
	validateDoctorJSONSchema(t, doctorNode(t), raw)
	code, text, stderr := doctorRun(t)
	want := "Codex MCP peer version unknown (the registered peer command could not be resolved on PATH): /Users/example/.codex/config.toml"
	if code != exitOK || stderr != "" || !strings.Contains(flatText(text), want) {
		t.Fatalf("human unverified warning: exit=%d stderr=%q stdout=%q", code, stderr, text)
	}
}

func pinExpiringRate(t *testing.T) string {
	t.Helper()
	const model = "fixture-expiring"
	pricing.Rates[model] = pricing.Rate{Input: 4, CachedInput: 0.4, Output: 20, AsOf: "2026-11-07", ValidUntil: "2026-11-30", Source: "fixture"}
	t.Cleanup(func() { delete(pricing.Rates, model) })
	return model
}

func TestDoctorRateNoticesDeterministicAcrossExpiry(t *testing.T) {
	doctorFixture(t)
	expiring := pinExpiringRate(t)

	pinDoctorNow(t, time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC))
	if _, before, _ := doctorRun(t); !strings.Contains(flatText(before), expiring+" list price ends 2026-11-30; update peer") || strings.Contains(before, "price expired") {
		t.Fatalf("doctor must warn before expiry, regardless of the real date: %q", before)
	}

	pinDoctorNow(t, time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC))
	if _, after, _ := doctorRun(t); !strings.Contains(flatText(after), expiring+" list price expired 2026-11-30; update peer") {
		t.Fatalf("doctor must say expired/withheld after expiry, regardless of the real date: %q", after)
	}

	pinDoctorNow(t, doctorFixtureNow)
	if _, quiet, _ := doctorRun(t); strings.Contains(quiet, "list price") {
		t.Fatalf("doctor must say nothing at the quiet baseline clock: %q", quiet)
	}
}

func TestDoctorUnknownBoundedAndSecretSafe(t *testing.T) {
	root := doctorFixture(t)
	for _, body := range []string{
		`case "$*" in "--version") echo 'codex-cli 0.154.0';; "login status") echo 'SECRET and arbitrary status';; *) exit 99;; esac`,
		`case "$*" in "--version") echo 'SECRET';; "login status") echo 'Logged in using an API key: SECRET' >&2;; *) exit 99;; esac`,
	} {
		doctorFake(t, root, "codex", body)
		code, out, stderr := doctorRun(t, "--json")
		if code != 8 || stderr != "" || !strings.Contains(out, `"status":"unknown"`) || strings.Contains(out, "SECRET") {
			t.Fatalf("unknown/bounded/secret: %d %q %q", code, out, stderr)
		}
	}
	for _, auth := range []string{`{"loggedIn":true,"authMethod":"api_key"}`, `malformed SECRET`, `{"loggedIn":true}`} {
		doctorFake(t, root, "claude", "case \"$*\" in \"--version\") echo '2.1.1 (Claude Code)';; \"auth status\") echo '"+auth+"';; *) exit 99;; esac")
		r := collectDoctor()
		if r.Seats[2].Status != "unknown" {
			t.Fatalf("unsupported auth guessed: %+v", r.Seats[2])
		}
	}
}

func TestDoctorCanonicalResolutionAndAgyEvidence(t *testing.T) {
	root := doctorFixtureWithSandbox(t)
	saved := doctorReadyCodex(t, root, "saved-codex")
	agy := doctorFake(t, root, "saved-agy", `case "$*" in "--version") echo '1.3.0';; "models") printf '`+gemini.DefaultModel+`\tGemini default\n';; *) echo 'MODEL CALL FORBIDDEN'; exit 99;; esac`)
	claude := doctorFake(t, root, "saved-claude", `case "$*" in "--version") echo '2.1.1 (Claude Code)';; "auth status") echo '{"loggedIn":true,"authMethod":"oauth_token"}';; *) exit 99;; esac`)
	config, _ := seatpaths.ConfigPath(os.Getenv, nil)
	if err := seatpaths.Write(config, map[string]string{"codex": saved, "agy": agy, "claude": claude}); err != nil {
		t.Fatal(err)
	}
	doctorFake(t, root, "codex", "exit 99")
	agy, _ = filepath.EvalSymlinks(agy)
	r := collectDoctor()
	wantCodexSource := "from seat-paths.json (" + saved + ")"
	wantClaudeSource := "from seat-paths.json (" + claude + ")"
	if r.Seats[0].Executable != saved || r.Seats[0].Status != "ready" || r.Seats[0].Source != wantCodexSource || r.Seats[2].Executable != claude || r.Seats[2].Status != "ready" || r.Seats[2].Source != wantClaudeSource || r.Seats[1].Executable != agy || r.Seats[1].Status != "ready" || r.Seats[1].Source != "setup-saved" {
		t.Fatalf("saved paths/evidence: %+v", r)
	}
	override := doctorFake(t, root, "override-agy", `case "$*" in "--version") echo '1.2.0';; *) exit 99;; esac`)
	t.Setenv("PEER_AGY_BIN", override)
	override, _ = filepath.EvalSymlinks(override)
	r = collectDoctor()
	if r.Seats[1].Executable != override || r.Seats[1].Source != "PEER_AGY_BIN" || !strings.Contains(r.Seats[1].Warning, "1.2.0") || r.Seats[1].HonorReason != string(fence.ReasonUnmeasured) {
		t.Fatalf("override version disclosure: %+v", r.Seats[1])
	}
	t.Setenv("PEER_AGY_BIN", "relative-invalid")
	r = collectDoctor()
	if r.Seats[1].Executable != "" || r.Seats[1].Status != "not installed" || r.Seats[1].Fix != "unset PEER_AGY_BIN" {
		t.Fatalf("invalid override fell back: %+v", r.Seats[1])
	}
}

func TestDoctorGeminiVersionDriftIsUnknownInCLIOutput(t *testing.T) {
	node := doctorNode(t)
	root := doctorFixture(t)
	pin, installed := doctorDriftVersion()
	agy := doctorFake(t, root, "agy", `case "$*" in "--version") echo 'agy `+installed+`';; "models") printf '`+gemini.DefaultModel+`\tGemini default\n';; *) exit 99;; esac`)
	t.Setenv("PEER_AGY_BIN", agy)
	token := filepath.Join(root, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(token), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte("TOKEN_NEVER_READ"), 0600); err != nil {
		t.Fatal(err)
	}

	code, raw, stderr := doctorRun(t, "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("drift with sign-in evidence must still be ready: %d %q", code, stderr)
	}
	validateDoctorJSONSchema(t, node, raw)
	var report struct {
		Ready bool `json:"ready"`
		Seats []struct {
			Seat             string `json:"seat"`
			Status           string `json:"status"`
			Version          string `json:"version"`
			Source           string `json:"source"`
			Note             string `json:"note"`
			Warning          string `json:"warning"`
			HonorReason      string `json:"honor_reason"`
			Caveat           string `json:"caveat"`
			Fix              string `json:"fix"`
			ClaimsUnmeasured bool   `json:"claims_unmeasured"`
		} `json:"seats"`
	}
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatalf("doctor JSON: %v\n%s", err, raw)
	}
	if !report.Ready || len(report.Seats) != len(seats.Default().Names()) {
		t.Fatalf("doctor JSON report = %+v", report)
	}
	geminiSeat := report.Seats[1]
	_, date, platform := gemini.MeasurementFor(runtime.GOOS)
	warning := "installed agy " + installed + " is older than measured agy " + pin + "; fence limits count as not enforced until this version is measured (measured " + date + " on " + platform + ") (unmeasured)"
	const caveat = "credential descriptor presence only; token validity and provider availability unchecked; peer-setup does not provision agy"
	if geminiSeat.Seat != "gemini" || geminiSeat.Status != "ready" || geminiSeat.Version != installed || geminiSeat.Source != "PEER_AGY_BIN" || !geminiSeat.ClaimsUnmeasured || geminiSeat.Warning != warning || geminiSeat.HonorReason != "unmeasured" || geminiSeat.Caveat != caveat || geminiSeat.Fix != "" || geminiSeat.Note != "" {
		t.Fatalf("gemini wire record = %+v", geminiSeat)
	}
	for _, want := range []string{`"warning":"` + warning + `"`, `"honor_reason":"unmeasured"`, `"caveat":"` + caveat + `"`, `"fix":""`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("doctor JSON omits structured %q:\n%s", want, raw)
		}
	}
	if !strings.Contains(raw, `"source":"PEER_AGY_BIN"`) {
		t.Fatalf("doctor JSON must disclose the agy source:\n%s", raw)
	}

	code, text, stderr := doctorRun(t)
	wantHuman := "NOT ENFORCED\ngemini  warns and runs: sandbox not tested on " + installed + ","
	if code != exitOK || stderr != "" || !strings.Contains(text, wantHuman) {
		t.Fatalf("doctor human output: exit=%d stderr=%q stdout=%q\nwant %q", code, stderr, text, wantHuman)
	}

	matchedAgy := doctorFake(t, root, "agy", `case "$*" in "--version") echo 'agy `+pin+`';; "models") printf '`+gemini.DefaultModel+`\tGemini default\n';; *) exit 99;; esac`)
	t.Setenv("PEER_AGY_BIN", matchedAgy)
	code, raw, stderr = doctorRun(t, "--json")
	if runtime.GOOS == "windows" {
		if err := json.Unmarshal([]byte(raw), &report); err != nil {
			t.Fatalf("matched-pin doctor JSON: %v\n%s", err, raw)
		}
		geminiSeat = report.Seats[1]
		if code != exitOK || !report.Ready || geminiSeat.Status != "ready" || geminiSeat.Version != pin || geminiSeat.HonorReason != "" || geminiSeat.Warning != "" {
			t.Fatalf("the measured version on Windows must be ready with no open limit: exit=%d %+v", code, geminiSeat)
		}
		if strings.Contains(raw, "agy version drift") {
			t.Fatalf("matched pin must not be reported as version drift: %s", raw)
		}
		return
	}
	if code != exitOK || stderr != "" {
		t.Fatalf("matched pin with every macOS cell measured must be ready: %d %q %s", code, stderr, raw)
	}
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatalf("matched-pin doctor JSON: %v\n%s", err, raw)
	}
	geminiSeat = report.Seats[1]
	if !report.Ready || geminiSeat.Seat != "gemini" || geminiSeat.Status != "ready" || geminiSeat.Version != pin ||
		geminiSeat.Warning != "" || geminiSeat.HonorReason != "" || geminiSeat.Fix != "" || geminiSeat.Note != "" {
		t.Fatalf("matched pin with every macOS cell measured must be ready with no fence warning: %+v", geminiSeat)
	}
	if strings.Contains(raw, "agy version drift") {
		t.Fatalf("matched pin must not be reported as version drift: %s", raw)
	}
}

func TestDoctorVersionDriftWordingWire(t *testing.T) {
	codexMeasured, _, _ := codex.MeasurementFor(runtime.GOOS)
	claudeMeasured, _, _ := claude.MeasurementFor(runtime.GOOS)
	copilotMeasured, _, _ := copilot.Measurement()
	agyMeasured := gemini.CheckAgyVersion("").Pin
	for _, tc := range []struct {
		name, seat, installed, measured, expectedDirection string
	}{
		{"codex older", "codex", "0.154.0", codexMeasured, "is older than measured codex-cli " + codexMeasured},
		{"codex newer", "codex", "0.200.0", codexMeasured, "is newer than measured codex-cli " + codexMeasured},
		{"codex unparseable", "codex", "not-a-version", codexMeasured, "differs from measured codex-cli " + codexMeasured},
		{"claude older", "claude", "2.1.1", claudeMeasured, "is older than measured claude CLI " + claudeMeasured},
		{"claude newer", "claude", "9.9.9", claudeMeasured, "is newer than measured claude CLI " + claudeMeasured},
		{"claude unparseable", "claude", "not-a-version", claudeMeasured, "differs from measured claude CLI " + claudeMeasured},
		{"copilot older", "copilot", "1.0.100", copilotMeasured, "is older than measured copilot " + copilotMeasured},
		{"copilot newer", "copilot", "9.9.9", copilotMeasured, "is newer than measured copilot " + copilotMeasured},
		{"agy older", "gemini", "1.1.18", agyMeasured, "is older than measured agy " + agyMeasured},
		{"agy newer", "gemini", "9.9.9", agyMeasured, "is newer than measured agy " + agyMeasured},
		{"agy unparseable", "gemini", "not-a-version", agyMeasured, "differs from measured agy " + agyMeasured},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := doctorFixtureWithSandbox(t)
			var path string
			switch tc.seat {
			case "codex":
				path = doctorFake(t, root, "codex", `case "$*" in "--version") echo 'codex-cli `+tc.installed+`';; "login status") echo 'Logged in using ChatGPT';; *) exit 99;; esac`)
			case "claude":
				path = doctorFake(t, root, "claude", `case "$*" in "--version") echo '`+tc.installed+` (Claude Code)';; "auth status") echo '{"loggedIn":true,"authMethod":"claude.ai"}';; *) exit 99;; esac`)
			case "copilot":
				// Drift wording is the same everywhere; only darwin runs the fuller sign-in preflight.
				pinDoctorGeminiHost(t, "darwin", gemini.FenceCheck{Verified: true})
				doctorFake(t, root, "copilot", `case "$*" in "--version") echo 'GitHub Copilot CLI `+tc.installed+`.';; "--help --no-auto-update") printf 'Commands:\n  login  Authenticate\n\n';; *) exit 99;; esac`)
				doctorFake(t, root, "security", `exit 0`)
				copilotHome := filepath.Join(root, ".copilot")
				if err := os.MkdirAll(copilotHome, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(copilotHome, "config.json"), []byte(`{"loggedInUsers":[{"login":"octo"}],"lastLoggedInUser":{"host":"https://github.com","login":"octo"},"authTokens":{"https://github.com:octo":{"token":"x"}}}`), 0600); err != nil {
					t.Fatal(err)
				}
			case "gemini":
				path = doctorFake(t, root, "agy", `case "$*" in "--version") echo 'agy `+tc.installed+`';; "models") printf '`+gemini.DefaultModel+`\tGemini default\n';; *) exit 99;; esac`)
				t.Setenv("PEER_AGY_BIN", path)
				token := filepath.Join(root, ".gemini", "antigravity-cli", "antigravity-oauth-token")
				if err := os.MkdirAll(filepath.Dir(token), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(token, []byte("TOKEN_NEVER_READ"), 0600); err != nil {
					t.Fatal(err)
				}
			}

			code, raw, stderr := doctorRun(t, "--json")
			if code != exitOK || stderr != "" {
				t.Fatalf("doctor JSON exit=%d stderr=%q raw=%s", code, stderr, raw)
			}
			var report doctorReport
			if err := json.Unmarshal([]byte(raw), &report); err != nil {
				t.Fatal(err)
			}
			var seat doctorSeat
			for _, candidate := range report.Seats {
				if candidate.Seat == tc.seat {
					seat = candidate
					break
				}
			}
			if seat.Seat == "" || seat.Status != "ready" || !seat.ClaimsUnmeasured {
				t.Fatalf("wire seat = %+v", seat)
			}
			if strings.HasPrefix(tc.installed, "not-") && strings.Contains(raw, tc.installed) {
				t.Fatalf("doctor relayed unparseable vendor output: %s", raw)
			}
			if !strings.Contains(seat.Note+seat.Warning, tc.expectedDirection) || (!strings.Contains(seat.Note+seat.Warning, "fence limits count as not enforced") && !strings.Contains(seat.Note+seat.Warning, "fence claims stand unchanged")) {
				t.Fatalf("wire drift wording = note %q warning %q, want %q and consequence", seat.Note, seat.Warning, tc.expectedDirection)
			}
			code, human, stderr := doctorRun(t)
			if code != exitOK || stderr != "" {
				t.Fatalf("human drift qualification: exit=%d stderr=%q output=%q", code, stderr, human)
			}
			if tc.seat == "gemini" || tc.seat == "copilot" {
				if !strings.Contains(human, "NOT ENFORCED\n"+tc.seat+" ") {
					t.Fatalf("human drift qualification: output=%q", human)
				}
				return
			}
			if strings.Contains(human, "NOT ENFORCED") {
				t.Fatalf("human drift qualification still contradicts the standing-claims note: output=%q", human)
			}
			if !strings.Contains(flatText(human), tc.seat+" ready ") {
				t.Fatalf("human drift qualification: output=%q", human)
			}
		})
	}
}

// On linux doctor never reads Copilot config, so sign-in stays unknown while the drift note is unchanged.
func TestDoctorCopilotVersionDriftLinuxKeepsWordingButStaysUnprobed(t *testing.T) {
	root := doctorFixture(t)
	pinDoctorGeminiHost(t, "linux", gemini.FenceCheck{Verified: true})
	installed := "1.0.100"
	doctorFake(t, root, "copilot", `case "$*" in "--version") echo 'GitHub Copilot CLI `+installed+`.';; "--help --no-auto-update") printf 'Commands:\n  login  Authenticate\n\n';; *) exit 99;; esac`)
	doctorFake(t, root, "security", `exit 0`)
	copilotHome := filepath.Join(root, ".copilot")
	if err := os.MkdirAll(copilotHome, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copilotHome, "config.json"), []byte(`{"loggedInUsers":[{"login":"octo"}],"lastLoggedInUser":{"host":"https://github.com","login":"octo"},"authTokens":{"https://github.com:octo":{"token":"x"}}}`), 0600); err != nil {
		t.Fatal(err)
	}

	code, raw, stderr := doctorRun(t, "--json")
	if stderr != "" {
		t.Fatalf("doctor JSON stderr=%q raw=%s", stderr, raw)
	}
	if code != exitDoctorNotReady {
		t.Fatalf("doctor exit = %d, want %d: on linux copilot's status stays unknown rather than ready, so the overall report is not-ready", code, exitDoctorNotReady)
	}
	var report doctorReport
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatal(err)
	}
	var seat doctorSeat
	for _, candidate := range report.Seats {
		if candidate.Seat == "copilot" {
			seat = candidate
			break
		}
	}
	if seat.Seat == "" {
		t.Fatalf("copilot seat missing from report: %+v", report)
	}
	if seat.Status != "unknown" {
		t.Fatalf("linux copilot status = %q, want %q (sign-in is not probed on linux)", seat.Status, "unknown")
	}
	if !seat.ClaimsUnmeasured {
		t.Fatalf("linux copilot seat = %+v, want ClaimsUnmeasured for a drifted install", seat)
	}
	measuredVer, _, _ := copilot.Measurement()
	if !strings.Contains(seat.Note, "is older than measured copilot "+measuredVer) || !strings.Contains(seat.Note, "fence limits count as not enforced until this version is measured") {
		t.Fatalf("linux copilot note lost its drift wording: %q", seat.Note)
	}
	if !strings.Contains(seat.Note, "Copilot sign-in is checked only when the provider starts; peer does not inspect credential config") {
		t.Fatalf("linux copilot note lost its not-probed wording: %q", seat.Note)
	}
}

func TestDoctorClaudeDriftLoginUserFailureKeepsWireDisclosures(t *testing.T) {
	root := doctorFixture(t)
	claudeBin := doctorFake(t, root, "claude", "exit 99")
	old := collectDoctorFn
	collectDoctorFn = func() doctorReport {
		return doctor.Collect(context.Background(), doctor.Dependencies{
			Roster:   []string{"claude"},
			Platform: "darwin",
			Getenv: func(key string) string {
				if key == "HOME" || key == "XDG_CONFIG_HOME" {
					return root
				}
				return ""
			},
			Home: func() (string, error) { return root, nil },
			LookPath: func(name string) (string, error) {
				if name != "claude" {
					return "", os.ErrNotExist
				}
				return claudeBin, nil
			},
			Probe: func(_ context.Context, _ string, args ...string) (string, error) {
				if len(args) != 1 || args[0] != "--version" {
					t.Fatalf("unexpected Claude probe %q", args)
				}
				return "2.1.1 (Claude Code)", nil
			},
			LoginUser: func() (string, error) { return "", errors.New("no passwd entry") },
		})
	}
	t.Cleanup(func() { collectDoctorFn = old })

	measured, date, platform := claude.Measurement()
	wantDrift := "installed claude CLI 2.1.1 is older than measured claude CLI " + measured + "; fence claims stand unchanged (measured " + date + " on " + platform + ")"
	wantUser := "cannot determine user (USER unset); the claude CLI looks up its login under USER"
	wantNote := wantDrift + "; " + wantUser

	code, raw, stderr := doctorRun(t, "--json")
	if code != exitDoctorNotReady || stderr != "" {
		t.Fatalf("doctor JSON exit=%d stderr=%q raw=%s", code, stderr, raw)
	}
	var report doctorReport
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Seats) != 1 {
		t.Fatalf("doctor JSON seats = %+v", report.Seats)
	}
	seat := report.Seats[0]
	if seat.Seat != "claude" || seat.Status != "unknown" || seat.Note != wantNote || !seat.ClaimsUnmeasured || seat.Fix != "set USER to your login name" {
		t.Fatalf("Claude JSON loses drift or USER disclosure: %+v", seat)
	}

	code, human, stderr := doctorRun(t)
	if code != exitDoctorNotReady || stderr != "" || !strings.Contains(flatText(human), "claude unknown 2.1.1") || !strings.Contains(flatText(human), "FIX claude cannot determine user (USER unset);") || !strings.Contains(human, "claude  set USER to your login name") {
		t.Fatalf("Claude human output loses drift or USER disclosure: exit=%d stderr=%q output=%q", code, stderr, human)
	}
}

func TestDoctorCopilotUnavailableOrUnparseableVersionKeepsOfflineEvidence(t *testing.T) {
	root := doctorFixture(t)
	copilotBin := doctorFake(t, root, "copilot", "exit 99")
	securityBin := doctorFake(t, root, "security", "exit 99")
	copilotHome := filepath.Join(root, ".copilot")
	if err := os.MkdirAll(copilotHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copilotHome, "config.json"), []byte(`{"loggedInUsers":[{"login":"octo"}],"lastLoggedInUser":{"host":"https://github.com","login":"octo"},"authTokens":{"https://github.com:octo":{"token":"x"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	old := collectDoctorFn
	t.Cleanup(func() { collectDoctorFn = old })
	measured, date, platform := copilot.Measurement()
	wantNote := "installed copilot version unavailable vs measured copilot " + measured + "; fence limits count as not enforced until this version is measured (measured " + date + " on " + platform + ")" +
		"; Copilot exposes no zero-quota sign-in status verb; sign-in was not probed, using staged offline login config/keychain evidence"

	for _, tc := range []struct {
		name, raw string
		err       error
	}{
		{name: "probe unavailable", err: errors.New("offline version probe failed")},
		{name: "unparseable version", raw: "not-a-version"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			collectDoctorFn = func() doctorReport {
				return doctor.Collect(context.Background(), doctor.Dependencies{
					Roster:   []string{"copilot"},
					Platform: "darwin",
					Getenv: func(key string) string {
						if key == "HOME" || key == "XDG_CONFIG_HOME" {
							return root
						}
						return ""
					},
					Home: func() (string, error) { return root, nil },
					LookPath: func(name string) (string, error) {
						switch name {
						case "copilot":
							return copilotBin, nil
						case "security":
							return securityBin, nil
						default:
							return "", os.ErrNotExist
						}
					},
					Probe: func(_ context.Context, path string, args ...string) (string, error) {
						name := filepath.Base(path)
						call := strings.TrimSuffix(name, filepath.Ext(name)) + " " + strings.Join(args, " ")
						calls = append(calls, call)
						switch call {
						case "copilot --version":
							return tc.raw, tc.err
						case "copilot --help --no-auto-update":
							return "Commands:\n  login  Authenticate\n\n", nil
						case "security find-generic-password -s copilot-cli":
							return "keychain metadata", nil
						default:
							t.Fatalf("unexpected Copilot probe %q", call)
							return "", nil
						}
					},
				})
			}

			code, raw, stderr := doctorRun(t, "--json")
			if code != exitOK || stderr != "" {
				t.Fatalf("doctor JSON exit=%d stderr=%q raw=%s", code, stderr, raw)
			}
			var report doctorReport
			if err := json.Unmarshal([]byte(raw), &report); err != nil {
				t.Fatal(err)
			}
			if len(report.Seats) != 1 {
				t.Fatalf("doctor JSON seats = %+v", report.Seats)
			}
			seat := report.Seats[0]
			if seat.Seat != "copilot" || seat.Status != "ready" || seat.Version != "" || !seat.ClaimsUnmeasured || seat.Note != wantNote || seat.Warning != "" || seat.Caveat != "zero-quota status evidence only; token validity and provider availability unchecked" || seat.Fix != "" {
				t.Fatalf("Copilot JSON lost version qualification or local evidence: %+v", seat)
			}
			if got := strings.Join(calls, ";"); got != "copilot --version;copilot --help --no-auto-update;security find-generic-password -s copilot-cli" {
				t.Fatalf("Copilot version qualification skipped config/keychain evidence: %q", got)
			}
			if tc.raw != "" && strings.Contains(raw, tc.raw) {
				t.Fatalf("doctor JSON relayed unparseable Copilot output: %s", raw)
			}

			code, human, stderr := doctorRun(t)
			if code != exitOK || stderr != "" || !strings.Contains(human, "NOT ENFORCED\ncopilot  version unknown; its sandbox was tested on ") {
				t.Fatalf("Copilot human output lost version qualification or local evidence: exit=%d stderr=%q output=%q", code, stderr, human)
			}
			if tc.raw != "" && strings.Contains(human, tc.raw) {
				t.Fatalf("doctor human output relayed unparseable Copilot output: %s", human)
			}
		})
	}
}

func TestDoctorGeminiUnavailableDefaultModelRendersHumanAndJSON(t *testing.T) {
	node := doctorNode(t)
	root := doctorFixture(t)
	pin, _ := doctorDriftVersion()
	const alternative = "gemini-4-helium-medium"
	agy := doctorFake(t, root, "agy", `case "$*" in
"--version") echo 'agy `+pin+`';;
"models") printf '`+alternative+`\tGemini 4 Helium (Medium)\n';;
*) echo 'MODEL CALL FORBIDDEN' >&2; exit 99;; esac`)
	t.Setenv("PEER_AGY_BIN", agy)
	t.Setenv("PEER_MODEL_GEMINI", gemini.DefaultModel)
	token := filepath.Join(root, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(token), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte("TOKEN_NEVER_READ"), 0600); err != nil {
		t.Fatal(err)
	}

	code, raw, stderr := doctorRun(t, "--json")
	if code != exitDoctorNotReady || stderr != "" {
		t.Fatalf("doctor JSON exit: %d %q", code, stderr)
	}
	validateDoctorJSONSchema(t, node, raw)
	var report doctorReport
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatalf("doctor JSON: %v\n%s", err, raw)
	}
	seat := report.Seats[1]
	warning := "agy does not offer the model peer requests for gemini (" + gemini.DefaultModel + "); `peer ask gemini` would fail at spawn"
	if seat.Status != "not ready" || seat.Warning != warning || !strings.Contains(seat.Fix, "PEER_MODEL_GEMINI") || !strings.Contains(seat.Fix, alternative) {
		t.Fatalf("doctor JSON model availability = %+v", seat)
	}

	code, text, stderr := doctorRun(t)
	if code != exitDoctorNotReady || stderr != "" || !strings.Contains(flatText(text), "gemini blocked") || !strings.Contains(flatText(text), warning) || !strings.Contains(text, "gemini  set PEER_MODEL_GEMINI") || !strings.Contains(text, alternative) {
		t.Fatalf("doctor human model availability: exit=%d stderr=%q stdout=%q", code, stderr, text)
	}
}

func TestDoctorGeminiVersionDriftWithoutTokenKeepsSignInFix(t *testing.T) {
	node := doctorNode(t)
	root := doctorFixture(t)
	pinDoctorGeminiSignIn(t, func(context.Context, string, string) error {
		return &driver.SignInError{Seat: "gemini", Code: driver.SignInNotSignedIn, Message: "fixture descriptor absent"}
	})
	pin, installed := doctorDriftVersion()
	witness := filepath.Join(t.TempDir(), "sign-in-witness")
	t.Setenv("PEER_TEST_DOCTOR_SIGN_IN_WITNESS", witness)
	agy := doctorFake(t, root, "agy", `case "$*" in
"--version") echo 'agy `+installed+`';;
"") printf signed-in > "$PEER_TEST_DOCTOR_SIGN_IN_WITNESS";;
*) exit 99;; esac`)
	t.Setenv("PEER_AGY_BIN", agy)

	code, raw, stderr := doctorRun(t, "--json")
	if code != exitDoctorNotReady || stderr != "" {
		t.Fatalf("drift without token exit: %d %q", code, stderr)
	}
	validateDoctorJSONSchema(t, node, raw)
	var report doctorReport
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatalf("doctor JSON: %v\n%s", err, raw)
	}
	seat := report.Seats[1]
	_, date, platform := gemini.MeasurementFor(runtime.GOOS)
	wantWarning := "installed agy " + installed + " is older than measured agy " + pin + "; fence limits count as not enforced until this version is measured (measured " + date + " on " + platform + ") (unmeasured)"
	// macOS t.TempDir is under the /var -> /private/var symlink, so compare via EvalSymlinks
	// and build the expected sign-in step from the path doctor actually reported.
	if a, b := evalOrSelf(agy), evalOrSelf(seat.Executable); a != b {
		t.Fatalf("doctor resolved %q, want %q", seat.Executable, agy)
	}
	wantSignIn := "sign in: run " + doctorAuthFix(seat.Executable) + " and complete the login"
	if seat.Status != "not signed in" || seat.Source != "PEER_AGY_BIN" || !seat.ClaimsUnmeasured || seat.HonorReason != string(fence.ReasonUnmeasured) || seat.Warning != wantWarning || seat.Fix != wantSignIn || !strings.Contains(seat.Caveat, "no recognized offline OAuth signal") {
		t.Fatalf("drift without token record: %+v", seat)
	}
	if strings.Contains(seat.Fix, "PEER_AGY_BIN") {
		t.Fatalf("fix must not instruct fetching the unobtainable measured build: %q", seat.Fix)
	}
	if runtime.GOOS != "windows" {
		if out, err := exec.Command("/bin/sh", "-c", doctorAuthFix(seat.Executable)).CombinedOutput(); err != nil {
			t.Fatalf("the only remedy step is not runnable: %v %s", err, out)
		}
		if got, err := os.ReadFile(witness); err != nil || string(got) != "signed-in" {
			t.Fatalf("the remedy step did not reach agy: %q %v", got, err)
		}
	}
	code, text, stderr := doctorRun(t)
	wantHuman := "FIX\ngemini  " + wantSignIn
	if code != exitDoctorNotReady || stderr != "" || !strings.Contains(text, wantHuman) {
		t.Fatalf("single-step remedy is not rendered: exit=%d stderr=%q stdout=%q", code, stderr, text)
	}
}

func TestDoctorHumanOutputSplitsMultilineFix(t *testing.T) {
	root := doctorFixture(t)
	pinDoctorGeminiSignIn(t, func(context.Context, string, string) error {
		return &driver.SignInError{Seat: "gemini", Code: driver.SignInNotSignedIn, Message: "fixture descriptor absent"}
	})
	pinDoctorGeminiHost(t, "freebsd", gemini.FenceCheck{Verified: true})
	pin, _ := doctorDriftVersion()
	agy := doctorFake(t, root, "agy", `case "$*" in "--version") echo 'agy `+pin+`';; *) exit 99;; esac`)
	t.Setenv("PEER_AGY_BIN", agy)

	code, text, stderr := doctorRun(t)
	wantFix := "use gemini on macOS, Linux or Windows for an enforced fence; here treat its boundaries as unverified"
	wantSignIn := "sign in: run " + doctorShellCommand("freebsd", evalOrSelf(agy)) + " and complete the login"
	if code != exitDoctorNotReady || stderr != "" || !strings.Contains(text, "gemini  "+wantFix+"\n        "+wantSignIn) {
		t.Fatalf("multiline fix must render as separate lines: exit=%d stderr=%q stdout=%q", code, stderr, text)
	}
}

func TestDoctorGeminiUnavailableVersionElidesKnownDriverNote(t *testing.T) {
	root := doctorFixture(t)
	pin, _ := doctorDriftVersion()
	agy := doctorFake(t, root, "agy", `case "$*" in "--version") exit 1;; *) exit 99;; esac`)
	t.Setenv("PEER_AGY_BIN", agy)

	code, raw, stderr := doctorRun(t, "--json")
	if code != exitDoctorNotReady || stderr != "" {
		t.Fatalf("unavailable-version exit: %d %q", code, stderr)
	}
	var report doctorReport
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatalf("doctor JSON: %v\n%s", err, raw)
	}
	seat := report.Seats[1]
	_, date, platform := gemini.MeasurementFor(runtime.GOOS)
	wantWarning := "installed agy version unavailable vs measured agy " + pin + "; fence limits count as not enforced until this version is measured (measured " + date + " on " + platform + ") (unmeasured)"
	if seat.Status != "unknown" || seat.Note != "" || seat.Warning != wantWarning {
		t.Fatalf("known unavailable-version note was not structured: %+v", seat)
	}
}

func TestDoctorGeminiReportsFrozenHash(t *testing.T) {
	root := doctorFixture(t)
	pin, _ := doctorDriftVersion()
	frozenSHA := strings.Repeat("a", 64)
	pinDoctorGeminiHost(t, "darwin", gemini.FenceCheck{Verified: true, FrozenSHA256: frozenSHA})
	agy := doctorFake(t, root, "agy", `case "$*" in
"--version") echo 'agy `+pin+`';;
"models") printf '`+gemini.DefaultModel+`\tGemini default\n';;
*) exit 99;; esac`)
	t.Setenv("PEER_AGY_BIN", agy)
	token := filepath.Join(root, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(token), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte("TOKEN_NEVER_READ"), 0o600); err != nil {
		t.Fatal(err)
	}

	code, raw, stderr := doctorRun(t, "--json")
	if code != exitOK || stderr != "" || !strings.Contains(raw, "SHA-256 of the frozen agy copy doctor rehearsed with "+frozenSHA) {
		t.Fatalf("doctor JSON does not report the verified frozen hash: code=%d stderr=%q output=%q", code, stderr, raw)
	}
}

func TestDoctorGeminiUnrecognizedVersionKeepsDriverNote(t *testing.T) {
	root := doctorFixture(t)
	agy := doctorFake(t, root, "agy", `case "$*" in "--version") echo '1.2';; *) exit 99;; esac`)
	t.Setenv("PEER_AGY_BIN", agy)

	code, raw, stderr := doctorRun(t, "--json")
	if code != exitDoctorNotReady || stderr != "" {
		t.Fatalf("unrecognized version exit: %d %q", code, stderr)
	}
	var report doctorReport
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatalf("doctor JSON: %v\n%s", err, raw)
	}
	seat := report.Seats[1]
	if seat.Version != "" || seat.Status != "unknown" || seat.HonorReason != string(fence.ReasonUnmeasured) || !strings.Contains(seat.Note, "agy version output was not recognized") {
		t.Fatalf("unrecognized version record: %+v", seat)
	}
	code, text, stderr := doctorRun(t)
	if code != exitDoctorNotReady || stderr != "" || !strings.Contains(text, "NOT ENFORCED\ngemini  version unknown; its sandbox was tested on ") {
		t.Fatalf("unrecognized version human output: exit=%d stderr=%q stdout=%q", code, stderr, text)
	}
}

func TestDoctorJSONSchemaAndUsage(t *testing.T) {
	node := doctorNode(t)
	doctorFixture(t)
	originalCWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(originalCWD) })
	operatorCWD := t.TempDir()
	if err := os.WriteFile(filepath.Join(operatorCWD, ".peerrobots.deny"), []byte("operator stop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(operatorCWD); err != nil {
		t.Fatal(err)
	}
	wantStartDenyGate := denygate.Inspect("")
	if !wantStartDenyGate.CWDDenied {
		t.Fatalf("marker must deny the live doctor working directory: %+v", wantStartDenyGate)
	}
	code, out, stderr := doctorRun(t, "--json")
	if code != 8 || stderr != "" {
		t.Fatalf("report boundary: %d %q", code, stderr)
	}
	code, human, stderr := doctorRun(t)
	if code != 8 || stderr != "" || !strings.Contains(human, "deny list  agents can't start in this folder") {
		t.Fatalf("human start-gate report: code=%d stderr=%q output=%q", code, stderr, human)
	}
	if err := os.Chdir(originalCWD); err != nil {
		t.Fatal(err)
	}
	validateDoctorJSONSchema(t, node, out)
	var report doctorReport
	if err := json.Unmarshal([]byte(out), &report); err != nil || report.StartDenyGate != wantStartDenyGate {
		t.Fatalf("start deny gate report: %+v (%v)", report.StartDenyGate, err)
	}
	for _, args := range [][]string{{"--live"}, {"extra"}, {"--json", "--bogus"}} {
		code, out, stderr = doctorRun(t, args...)
		if code != 2 || out != "" || !strings.Contains(stderr, "usage: peer doctor") {
			t.Fatalf("usage: %d %q %q", code, out, stderr)
		}
	}
	code, out, stderr = doctorRun(t, "--help")
	if code != 0 || !strings.Contains(out, "8 otherwise") || !strings.Contains(out, "signed in") || stderr != "" {
		t.Fatalf("help: %d %q %q", code, out, stderr)
	}
	var b bytes.Buffer
	if err := helpExitCodes(&b, false); err != nil || !strings.Contains(b.String(), "8  doctor") || !strings.Contains(b.String(), "a different agent version alone does not exit 8") {
		t.Fatalf("exit table: %v %s", err, b.String())
	}
}

func TestDoctorSchemaHonorReasonEnumMatchesFence(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "schemas", "doctor.v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties struct {
			Seats struct {
				Items struct {
					Properties map[string]struct {
						Enum []string `json:"enum"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"seats"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	got, ok := schema.Properties.Seats.Items.Properties["honor_reason"]
	if !ok {
		t.Fatal("doctor schema omits honor_reason")
	}
	want := []string{"", string(fence.ReasonUnset), string(fence.ReasonUnbuilt), string(fence.ReasonUnmeasured), string(fence.ReasonUnderived), string(fence.ReasonStructural)}
	if !reflect.DeepEqual(got.Enum, want) {
		t.Fatalf("honor_reason enum = %#v, want %#v", got.Enum, want)
	}
}

func TestDoctorDispatchAndOutputFailure(t *testing.T) {
	doctorFixture(t)
	out, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	stderr, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	if code := run([]string{"doctor", "--json"}, out, stderr); code != 8 {
		t.Fatalf("dispatch exit: %d", code)
	}
	raw, _ := os.ReadFile(out.Name())
	if !bytes.Contains(raw, []byte(`"schema":"doctor.v1"`)) {
		t.Fatalf("dispatch report: %s", raw)
	}
	if code := runDoctor([]string{"--json"}, doctorFailedWriter{}, &bytes.Buffer{}); code != 5 {
		t.Fatalf("JSON write failure: %d", code)
	}
	if code := runDoctor(nil, doctorFailedWriter{}, &bytes.Buffer{}); code != 5 {
		t.Fatalf("text write failure: %d", code)
	}
}

type doctorFailedWriter struct{}

func (doctorFailedWriter) Write([]byte) (int, error) { return 0, os.ErrPermission }

func TestDoctorGeminiUsesNativeHomeResolver(t *testing.T) {
	root := doctorFixture(t)
	t.Setenv("HOME", "")
	profile := t.TempDir()
	t.Setenv("USERPROFILE", profile)
	doctorFake(t, root, "agy", `case "$*" in "--version") echo '1.3.0';; *) exit 99;; esac`)
	pinDoctorGeminiHost(t, "linux", gemini.FenceCheck{Verified: true})
	token := filepath.Join(profile, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(token), 0700); err != nil {
		t.Fatal(err)
	}
	const secret = "PROFILE_TOKEN_MUST_NOT_BE_READ_OR_CHANGED"
	if err := os.WriteFile(token, []byte(secret), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	resolver := func() (string, error) { calls++; return profile, nil }
	report := collectDoctorWithHome(resolver)
	if calls != 1 || !report.Ready || report.Seats[1].Status != "ready" || !strings.Contains(report.Seats[1].Caveat, "credential descriptor presence only") {
		t.Fatalf("native profile evidence not consumed: calls=%d report=%+v", calls, report)
	}
	raw, _ := json.Marshal(report)
	if bytes.Contains(raw, []byte(secret)) {
		t.Fatalf("token bytes leaked: %s", raw)
	}
	if got, err := os.ReadFile(token); err != nil || string(got) != secret {
		t.Fatalf("token changed: %q %v", got, err)
	}
	for _, tc := range []struct {
		name       string
		resolve    func() (string, error)
		wantStatus string
	}{
		{"resolver error", func() (string, error) { return profile, os.ErrPermission }, "unknown"},
		{"empty home", func() (string, error) { return "", nil }, "unknown"},
		{"absent descriptor", func() (string, error) { return t.TempDir(), nil }, "not signed in"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := collectDoctorWithHome(tc.resolve)
			wantFix := "sign in: run " + doctorShellCommand(doctorPlatform, got.Seats[1].Executable) + " and complete the login"
			if got.Ready || got.Seats[1].Status != tc.wantStatus || got.Seats[1].Fix != wantFix {
				t.Fatalf("missing home evidence guessed: %+v", got)
			}
		})
	}
}

func TestDoctorRepairTargetsResolvedExecutable(t *testing.T) {
	root := doctorFixture(t)
	witness := filepath.Join(t.TempDir(), "repair-witness")
	t.Setenv("PEER_TEST_DOCTOR_FIX_WITNESS", witness)
	custom := doctorFake(t, t.TempDir(), "custom codex 'seat", `case "$*" in
 "--version") echo 'codex-cli 0.154.0';;
 "login status") echo 'Not logged in' >&2; exit 1;;
 "login") echo login > "$PEER_TEST_DOCTOR_FIX_WITNESS";;
 *) echo 'unexpected argv' >&2; exit 99;; esac`)
	config, _ := seatpaths.ConfigPath(os.Getenv, nil)
	if err := seatpaths.Write(config, map[string]string{"codex": custom}); err != nil {
		t.Fatal(err)
	}
	report := collectDoctor()
	seat := report.Seats[0]
	if seat.Status != "not signed in" || seat.Executable != custom || seat.Fix != doctorAuthFix(custom, "login") {
		t.Fatalf("repair resolution: %+v", seat)
	}
	if _, err := os.Stat(filepath.Join(root, "codex")); !os.IsNotExist(err) {
		t.Fatal("fixture unexpectedly has PATH codex")
	}
	if runtime.GOOS != "windows" {
		cmd := exec.Command("/bin/sh", "-c", seat.Fix)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("fake emitted repair failed: %v %s", err, out)
		}
		if got, err := os.ReadFile(witness); err != nil || string(got) != "login\n" {
			t.Fatalf("repair did not reach exact fake: %q %v", got, err)
		}
	}
	for _, tc := range []struct{ platform, path, want string }{
		{"linux", "/tmp/custom codex 'seat", `'/tmp/custom codex '"'"'seat' login`},
		{"windows", `C:\custom codex 'seat.exe`, `& 'C:\custom codex ''seat.exe' login`},
	} {
		if got := doctorShellCommand(tc.platform, tc.path, "login"); got != tc.want {
			t.Fatalf("%s quoting: %q want %q", tc.platform, got, tc.want)
		}
	}
}

func evalOrSelf(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func TestDoctorDriftGoldenAllFourSeats(t *testing.T) {
	node := doctorNode(t)
	root := doctorFixtureWithSandbox(t)
	pinDoctorWSLInfo(t, wsl.Info{})
	pinDoctorGeminiHost(t, "darwin", gemini.FenceCheck{Verified: true})

	doctorFake(t, root, "codex", `case "$*" in "--version") echo 'codex-cli 0.154.0';; "login status") echo 'Logged in using ChatGPT';; *) exit 99;; esac`)
	agy := doctorFake(t, root, "agy", `case "$*" in "--version") echo 'agy 1.2.0';; "models") printf '`+gemini.DefaultModel+`\tGemini default\n';; *) exit 99;; esac`)
	t.Setenv("PEER_AGY_BIN", agy)
	doctorFake(t, root, "claude", `case "$*" in "--version") echo '2.1.1 (Claude Code)';; "auth status") echo '{"loggedIn":true,"authMethod":"claude.ai"}';; *) exit 99;; esac`)
	doctorFake(t, root, "copilot", `case "$*" in "--version") echo 'GitHub Copilot CLI 1.0.122.';; "--help --no-auto-update") printf 'Commands:\n  status  Show signed-in account\n\n';; "status --no-auto-update") echo 'Signed in as octo';; *) exit 99;; esac`)
	doctorFake(t, root, "git", `case "$*" in "-c core.hooksPath=`+os.DevNull+` version") echo 'git version 2.50.0';; *) exit 99;; esac`)
	doctorFake(t, root, "security", `exit 0`)

	token := filepath.Join(root, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(token), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte("TOKEN_NEVER_READ"), 0600); err != nil {
		t.Fatal(err)
	}
	copilotHome := filepath.Join(root, ".copilot")
	if err := os.MkdirAll(copilotHome, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copilotHome, "config.json"), []byte(`{"loggedInUsers":[{"login":"octo"}],"lastLoggedInUser":{"login":"octo"}}`), 0600); err != nil {
		t.Fatal(err)
	}

	code, raw, stderr := doctorRun(t, "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("doctor --json exit=%d stderr=%q raw=%s", code, stderr, raw)
	}
	validateDoctorJSONSchema(t, node, raw)

	codexPin, codexDate, codexPlat := codex.Measurement()
	geminiPin, geminiDate, geminiPlat := gemini.MeasurementFor("darwin")
	claudePin, claudeDate, claudePlat := claude.Measurement()
	copilotPin, copilotDate, copilotPlat := copilot.Measurement()

	var report doctorReport
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatal(err)
	}
	wantJSONDrift := map[string]struct {
		note, warning string
	}{
		"codex": {
			note: "installed codex-cli 0.154.0 is older than measured codex-cli " + codexPin + "; fence claims stand unchanged (measured " + codexDate + " on " + codexPlat + ")",
		},
		"gemini": {
			warning: "installed agy 1.2.0 is older than measured agy " + geminiPin + "; fence limits count as not enforced until this version is measured (measured " + geminiDate + " on " + geminiPlat + ") (unmeasured)",
		},
		"claude": {
			note: "installed claude CLI 2.1.1 is older than measured claude CLI " + claudePin + "; fence claims stand unchanged (measured " + claudeDate + " on " + claudePlat + ")",
		},
		"copilot": {
			note: "installed copilot 1.0.122 is newer than measured copilot " + copilotPin + "; fence limits count as not enforced until this version is measured (measured " + copilotDate + " on " + copilotPlat + ")",
		},
	}
	for _, seat := range report.Seats {
		want, ok := wantJSONDrift[seat.Seat]
		if !ok {
			t.Fatalf("unexpected doctor JSON seat: %+v", seat)
		}
		if !seat.ClaimsUnmeasured || seat.Note != want.note || seat.Warning != want.warning {
			t.Fatalf("%s JSON drift block = note %q warning %q claims_unmeasured=%v, want note %q warning %q and claims_unmeasured", seat.Seat, seat.Note, seat.Warning, seat.ClaimsUnmeasured, want.note, want.warning)
		}
		delete(wantJSONDrift, seat.Seat)
	}
	if len(wantJSONDrift) != 0 {
		t.Fatalf("doctor JSON omitted drift seats: %v", wantJSONDrift)
	}
	wantGolden := strings.Join([]string{
		"AGENT    STATE       VERSION    TESTED",
		"codex    ready       0.154.0    " + codexPin,
		"gemini   ready       1.2.0      " + geminiPin,
		"claude   ready       2.1.1      " + claudePin,
		"copilot  ready       1.0.122    " + copilotPin,
		"",
		"NOT ENFORCED",
		"gemini   warns and runs: sandbox not tested on 1.2.0, only on " + geminiPin,
		"copilot  warns and runs: sandbox not tested on 1.0.122, only on " + copilotPin,
	}, "\n") + "\n"

	code, human, stderr := doctorRun(t)
	if code != exitOK || stderr != "" || human != wantGolden {
		t.Fatalf("doctor golden output mismatch (exit=%d stderr=%q):\ngot:\n%s\nwant:\n%s", code, stderr, human, wantGolden)
	}
}

func flatText(s string) string { return strings.Join(strings.Fields(s), " ") }
