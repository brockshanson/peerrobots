// help_test.go
//
// These cells guard the two things that make a help surface rot: an index
// and a topic set that drift apart, and a verb reachable from the dispatch
// switch that nobody added to either. Both are silent failures — the tool
// still works, it just stops being able to explain itself, which is the
// exact condition the C2 walkthrough measured as 6/6 unanswerable.
package main

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	codexdriver "github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	geminidriver "github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestHelpIndexAndTopicsAgree(t *testing.T) {
	installOfflineNestForHelp(t)
	indexed := map[string]bool{}
	for _, g := range helpGroups {
		for _, name := range g.Names {
			if indexed[name] {
				t.Errorf("%q appears in more than one help group", name)
			}
			indexed[name] = true
			if _, ok := helpTopics[name]; !ok {
				t.Errorf("help group %q lists %q, which has no helpTopics entry", g.Title, name)
			}
		}
	}
	for name := range helpTopics {
		if !indexed[name] {
			t.Errorf("helpTopics has %q, which no help group lists — it is unreachable by browsing", name)
		}
	}
}

func TestEveryVerbHasHelp(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	body := string(src)
	start := strings.Index(body, "func run(args []string")
	if start < 0 {
		t.Fatal("could not find run() in main.go — this test reads the dispatch switch by text")
	}
	end := strings.Index(body[start:], "\n}\n")
	if end < 0 {
		t.Fatal("could not find the end of run()")
	}
	region := body[start : start+end]

	var found []string
	for _, line := range strings.Split(region, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, `case "`) {
			continue
		}
		for _, part := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(line, "case "), ":"), ",") {
			verb := strings.Trim(strings.TrimSpace(part), `"`)
			switch {
			case strings.HasPrefix(verb, "__"):
				continue
			case strings.HasPrefix(verb, "-"):
				continue
			}
			found = append(found, verb)
		}
	}
	if len(found) < 10 {
		t.Fatalf("only found %d verbs in run()'s switch (%v) — the text scan has broken", len(found), found)
	}
	for _, verb := range found {
		if _, ok := helpTopics[verb]; !ok {
			t.Errorf("verb %q is dispatched in run() but has no help topic", verb)
		}
	}
}

func TestEveryTopicRendersSomething(t *testing.T) {
	installOfflineNestForHelp(t)
	for name := range helpTopics {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			stdout, stderr := withFakeStdio(t, dir, "")
			if got := runHelp([]string{name}, stdout, stderr); got != exitOK {
				t.Fatalf("exit = %d, want %d (stderr=%q)", got, exitOK, readFile(t, stderr.Name()))
			}
			out := readFile(t, stdout.Name())
			if len(strings.TrimSpace(out)) < 40 {
				t.Errorf("`peer help %s` rendered %d bytes — that is not an answer:\n%s", name, len(out), out)
			}
		})
	}
}

func TestHelpGoesToStdoutAtZero(t *testing.T) {
	installOfflineNestForHelp(t)
	for _, args := range [][]string{{"--help"}, {"-h"}, {"help"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			dir := t.TempDir()
			stdout, stderr := withFakeStdio(t, dir, "")
			if got := run(args, stdout, stderr); got != exitOK {
				t.Errorf("exit = %d, want %d", got, exitOK)
			}
			if out := readFile(t, stdout.Name()); !strings.Contains(out, "peer help <verb>") {
				t.Errorf("stdout did not carry the index:\n%s", out)
			}
			if errOut := readFile(t, stderr.Name()); errOut != "" {
				t.Errorf("help wrote to stderr: %q", errOut)
			}
		})
	}
}

func TestUnknownVerbStaysAnError(t *testing.T) {
	dir := t.TempDir()
	stdout, stderr := withFakeStdio(t, dir, "")
	if got := run([]string{"stauts"}, stdout, stderr); got != exitUsage {
		t.Errorf("exit = %d, want %d", got, exitUsage)
	}
	if out := readFile(t, stdout.Name()); out != "" {
		t.Errorf("unknown verb wrote to stdout: %q", out)
	}
	errOut := readFile(t, stderr.Name())
	if !strings.Contains(errOut, `unknown verb "stauts"`) {
		t.Errorf("stderr did not name the verb:\n%s", errOut)
	}
	if !strings.Contains(errOut, `did you mean "status"`) {
		t.Errorf("stderr did not suggest the near miss:\n%s", errOut)
	}
}

func TestSuggest(t *testing.T) {
	verbs := helpVerbNames()
	cases := []struct{ typed, want string }{
		{"stauts", "status"},
		{"verison", "version"},
		{"hlep", "help"},
		{"com", "completion"}, // prefix beats edit distance
		{"asky", "ask"},
		{"xyzzyplughplover", ""},
	}
	for _, tc := range cases {
		if got := suggest(tc.typed, verbs); got != tc.want {
			t.Errorf("suggest(%q) = %q, want %q", tc.typed, got, tc.want)
		}
	}
}

func TestHelpUnknownTopicIsAnError(t *testing.T) {
	installOfflineNestForHelp(t)
	dir := t.TempDir()
	stdout, stderr := withFakeStdio(t, dir, "")
	if got := runHelp([]string{"bogus-topic"}, stdout, stderr); got != exitUsage {
		t.Errorf("exit = %d, want %d", got, exitUsage)
	}
	if out := readFile(t, stdout.Name()); out != "" {
		t.Errorf("wrote to stdout: %q", out)
	}
	if errOut := readFile(t, stderr.Name()); !strings.Contains(errOut, "topics:") {
		t.Errorf("stderr did not list the topics:\n%s", errOut)
	}
}

func TestUnfencedIsExplained(t *testing.T) {
	body, ok := helpBody("hire")
	if !ok {
		t.Fatal("no help body for hire")
	}
	lower := strings.ToLower(body)
	for _, want := range []string{"--unfenced", "--confirm-unfenced", "sandbox"} {
		if !strings.Contains(lower, want) {
			t.Errorf("hire help does not mention %q — G8 is not closed", want)
		}
	}
}

func TestConceptTopicsAnswerTheWalkthrough(t *testing.T) {
	cases := []struct {
		topic string
		gap   string
		want  []string
	}{
		{"envelopes", "G1: how to get a lost response back", []string{
			".peerrobots/envelopes/", "blob_path", ".peerrobots/blobs/sha256/",
		}},
		{"envelopes", "G4: where usage lands and how to read it", []string{
			"usage", "peer result",
		}},
		{"ask", "G3: the seat inherits no ambient context", []string{
			"self-contained", "not inherit",
		}},
		{"lifecycle", "G6: what a successful terminal state looks like", []string{
			"success", "terminal",
		}},
		{"lifecycle", "G5: stuck versus merely slow", []string{
			"stuck", "slow", "lease",
		}},
		{"fences", "the enforced/honor distinction", []string{
			"enforced", "honor",
		}},
	}
	for _, tc := range cases {
		body, ok := helpBody(tc.topic)
		if !ok {
			t.Errorf("%s: no help body for %q", tc.gap, tc.topic)
			continue
		}
		lower := strings.ToLower(body)
		for _, want := range tc.want {
			if !strings.Contains(lower, strings.ToLower(want)) {
				t.Errorf("%s: `peer help %s` does not mention %q", tc.gap, tc.topic, want)
			}
		}
	}
}

func TestHireHelpUsesSeatRegistryAndFollowUpLine(t *testing.T) {
	body := defaultHelpBody("hire")
	compact := strings.Join(strings.Fields(body), " ")
	for _, seat := range askseat.HireSeats {
		if !strings.Contains(compact, seat) {
			t.Errorf("hire help omits registered seat %q: %s", seat, body)
		}
	}
	if !strings.Contains(compact, "peer nudge") || !strings.Contains(compact, "peer hire harvest") {
		t.Errorf("hire help omits follow-up turns: %s", body)
	}
}

func TestAskQuickHelpAnswersFirstUseFriction(t *testing.T) {
	body := defaultHelpBody("ask")
	compact := strings.Join(strings.Fields(body), " ")
	for question, want := range map[string]string{
		"caller context":       "Agents do not inherit your chat, shell or open files",
		"per-seat repo access": "peer help seats",
		"lost response":        "peer result <id>",
	} {
		if !strings.Contains(compact, want) {
			t.Errorf("%s is not answerable from `peer ask --help`: missing %q:\n%s", question, want, body)
		}
	}
}

func TestHelpSeatsSaysWhatAClaudeHireNeeds(t *testing.T) {
	installOfflineNestForHelp(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	runHelp([]string{"seats"}, stdout, stderr)
	if out := readFile(t, stdout.Name()); runtime.GOOS != "windows" && !strings.Contains(out, "a hire    can't start: a Claude hire needs a sign-in token") {
		t.Errorf("`peer help seats` does not say what a Claude hire needs:\n%s", out)
	}
}

func TestHelpSeatsIsMeasuredNotWritten(t *testing.T) {
	installOfflineNestForHelp(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-fake-fake-fake-fake-fake")
	dir := t.TempDir()
	stdout, stderr := withFakeStdio(t, dir, "")
	if got := runHelp([]string{"seats"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want %d (stderr=%q)", got, exitOK, readFile(t, stderr.Name()))
	}
	out := readFile(t, stdout.Name())

	for _, seat := range askSeatsUnderTest() {
		if !strings.Contains(out, seat) {
			t.Errorf("`peer help seats` omits the seat %q", seat)
		}
	}
	if n := strings.Count(out, "  a hire    reads: "); n != len(askseat.HireSeats) {
		t.Errorf("`peer help seats` says what a hire reads %d times, want once for each of %v:\n%s", n, askseat.HireSeats, out)
	}
	for _, slat := range []string{"writes: ", "reads: ", "ledger: ", "net: ", "services: ", "secrets: "} {
		if !strings.Contains(out, slat) {
			t.Errorf("`peer help seats` omits the %q limit", slat)
		}
	}
	for _, seat := range askSeatsUnderTest() {
		reads, profile, lerr, ferr := seatAskProfile(seat, os.Getenv)
		if lerr != nil || ferr != nil {
			continue
		}
		if want := strings.Join(wrapList(fence.LimitsLine(profile, reads), pageWidth()-12), "\n"+strings.Repeat(" ", 12)); !strings.Contains(out, "  limits    "+want) {
			t.Errorf("`peer help seats` does not report %s's live limits %q:\n%s", seat, want, out)
		}
	}
}

func askSeatsUnderTest() []string { return askseat.AskSeats }

func TestHelpSeatsFsMatchesDefaultAskRequest(t *testing.T) {
	installOfflineNestForHelp(t)
	wantFS := string(engage.DefaultAskRequest()[fence.SlatFS])
	if wantFS == "" {
		t.Fatal("engage.DefaultAskRequest() carries no fs slat — test premise broken")
	}

	dir := t.TempDir()
	stdout, stderr := withFakeStdio(t, dir, "")
	if got := runHelp([]string{"seats"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want %d (stderr=%q)", got, exitOK, readFile(t, stderr.Name()))
	}
	out := readFile(t, stdout.Name())

	getenv := func(string) string { return "" }
	checked := 0
	for _, seat := range askSeatsUnderTest() {
		launcher, _, _, err := resolveAskLauncher(seat, "", "", getenv, io.Discard)
		if err != nil {
			continue
		}
		_, profile, err := engage.AskLimits(getenv, launcher)
		if err != nil {
			continue
		}
		sp, ok := profile[fence.SlatFS]
		if !ok {
			continue
		}
		checked++
		if want := "writes: " + fence.LimitWords(fence.SlatFS, sp); !strings.Contains(out, want) {
			t.Errorf("seat %q: `peer help seats` does not render %q (its own live grant for DefaultAskRequest):\n%s", seat, want, out)
		}
	}
	if checked == 0 {
		t.Fatal("no seat on this machine produced a fs grant to check against — this cell verified nothing")
	}
}

func TestHelpSeatsWithoutWhyOmitsDetail(t *testing.T) {
	installOfflineNestForHelp(t)
	dir := t.TempDir()
	stdout, stderr := withFakeStdio(t, dir, "")
	if got := runHelp([]string{"seats"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want %d (stderr=%q)", got, exitOK, readFile(t, stderr.Name()))
	}
	out := readFile(t, stdout.Name())
	if strings.Contains(out, "\n  why\n") {
		t.Errorf("`peer help seats` (no --why) printed the why section:\n%s", out)
	}
	if !strings.Contains(out, "--why") {
		t.Errorf("`peer help seats` does not point a reader at --why for the reason behind honor:\n%s", out)
	}
}

func TestHelpSeatsWhyRendersSummaryNotDetail(t *testing.T) {
	installOfflineNestForHelp(t)
	dir := t.TempDir()
	stdout, stderr := withFakeStdio(t, dir, "")
	if got := runHelp([]string{"seats", "--why"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want %d (stderr=%q)", got, exitOK, readFile(t, stderr.Name()))
	}
	out := readFile(t, stdout.Name())

	getenv := func(string) string { return "" }
	checked := 0
	for _, seat := range askSeatsUnderTest() {
		launcher, _, _, err := resolveAskLauncher(seat, "", "", getenv, io.Discard)
		if err != nil {
			continue
		}
		_, profile, err := engage.AskLimits(getenv, launcher)
		if err != nil {
			continue
		}
		block := seatWhyBlock(t, out, seat)
		for _, slat := range fence.AllSlats {
			sp, ok := profile[slat]
			if !ok {
				continue
			}
			checked++
			line, found := slatWhyLine(block, slat)
			if !found {
				t.Errorf("seat %q slat %q: --why output has no line for this slat", seat, slat)
				continue
			}
			if want := fence.PlainSummary(slat, sp); !strings.HasSuffix(line, want) {
				t.Errorf("seat %q slat %q: --why line does not end with its live summary %q:\n%s", seat, slat, want, line)
			}
			if sp.Detail != nil && *sp.Detail != "" && strings.Contains(out, *sp.Detail) {
				t.Errorf("seat %q slat %q: --why output still prints the provenance Detail %q", seat, slat, *sp.Detail)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no seat on this machine produced a fence to check against — this cell verified nothing")
	}
}

func seatWhyBlock(t *testing.T, out, seat string) string {
	t.Helper()
	for _, block := range strings.Split(out, "\n\n") {
		lines := strings.SplitN(block, "\n", 2)
		if lines[0] == seat {
			return block
		}
	}
	t.Fatalf("no %q block found in --why output", seat)
	return ""
}

func slatWhyLine(block string, slat fence.Slat) (string, bool) {
	prefix := fmt.Sprintf("    %-11s", fence.Label(slat))
	for _, line := range strings.Split(block, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line, true
		}
	}
	return "", false
}

func TestHelpSeatsWhyRendersHonorReasonClass(t *testing.T) {
	installOfflineNestForHelp(t)
	dir := t.TempDir()
	stdout, stderr := withFakeStdio(t, dir, "")
	if got := runHelp([]string{"seats", "--why"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want %d (stderr=%q)", got, exitOK, readFile(t, stderr.Name()))
	}
	out := readFile(t, stdout.Name())
	doc := runSeatsWhyJSON(t)

	getenv := func(string) string { return "" }
	checked := 0
	for _, seat := range askSeatsUnderTest() {
		launcher, _, _, err := resolveAskLauncher(seat, "", "", getenv, io.Discard)
		if err != nil {
			continue
		}
		_, profile, err := engage.AskLimits(getenv, launcher)
		if err != nil {
			continue
		}
		block := seatWhyBlock(t, out, seat)
		for _, slat := range fence.AllSlats {
			sp, ok := profile[slat]
			if !ok || sp.Enforcement != fence.Honor || sp.HonorReason == "" {
				continue
			}
			checked++
			line, found := slatWhyLine(block, slat)
			if !found {
				t.Errorf("seat %q slat %q: --why output has no line for this slat at all", seat, slat)
				continue
			}
			want := "[" + string(sp.HonorReason) + "]"
			if !strings.Contains(line, want) {
				t.Errorf("seat %q slat %q: --why line missing class token %q:\n%s", seat, slat, want, line)
			}
		}
		for _, slat := range fence.AllSlats {
			for _, sub := range profile[slat].SubClaims {
				if sub.Enforcement != fence.Honor || sub.HonorReason == "" {
					continue
				}
				checked++
				got, found := jsonSubClaim(doc, seat, slat, sub.Name)
				if !found {
					t.Errorf("seat %q slat %q sub-claim %q: --why --json has no entry for this sub-claim", seat, slat, sub.Name)
					continue
				}
				if got.Class != string(sub.HonorReason) {
					t.Errorf("seat %q slat %q sub-claim %q: --why --json class = %q, want %q", seat, slat, sub.Name, got.Class, sub.HonorReason)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no seat on this machine produced a honor cell with a HonorReason to check against — this cell verified nothing")
	}
}

func TestHelpSeatsWhyLiftsTheNetHold(t *testing.T) {
	installOfflineNestForHelp(t)
	dir := t.TempDir()
	stdout, stderr := withFakeStdio(t, dir, "")
	if got := runHelp([]string{"seats", "--why"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want %d (stderr=%q)", got, exitOK, readFile(t, stderr.Name()))
	}
	out := readFile(t, stdout.Name())

	sections := strings.Count(out, "\n  why\n")
	if sections == 0 {
		t.Fatal("no seat rendered a why section — this cell cannot verify the net hold is lifted")
	}
	if strings.Contains(out, "HELD pending sample0019") {
		t.Errorf("net row still printed the HELD placeholder — sample0020 was supposed to lift it:\n%s", out)
	}
	if !strings.Contains(out, "net ") && !strings.Contains(out, "net\n") {
		t.Errorf("expected a net row to still print (with real content now), got:\n%s", out)
	}
}

func TestHelpWhyOnlyAppliesToSeats(t *testing.T) {
	installOfflineNestForHelp(t)
	dir := t.TempDir()
	stdout, stderr := withFakeStdio(t, dir, "")
	if got := runHelp([]string{"hire", "--why"}, stdout, stderr); got != exitUsage {
		t.Errorf("exit = %d, want %d", got, exitUsage)
	}
	if out := readFile(t, stdout.Name()); out != "" {
		t.Errorf("wrote to stdout on a rejected flag: %q", out)
	}
	if errOut := readFile(t, stderr.Name()); !strings.Contains(errOut, "seats") {
		t.Errorf("stderr did not explain --why is seats-only:\n%s", errOut)
	}
}

func TestHelpWhyNeedsATopic(t *testing.T) {
	installOfflineNestForHelp(t)
	dir := t.TempDir()
	stdout, stderr := withFakeStdio(t, dir, "")
	if got := runHelp([]string{"--why"}, stdout, stderr); got != exitUsage {
		t.Errorf("exit = %d, want %d", got, exitUsage)
	}
	if out := readFile(t, stdout.Name()); out != "" {
		t.Errorf("wrote to stdout on a bare --why: %q", out)
	}
}

func TestHelpWhyDoesNotCountAgainstTheTopicLimit(t *testing.T) {
	installOfflineNestForHelp(t)
	dir := t.TempDir()
	stdout, stderr := withFakeStdio(t, dir, "")
	if got := runHelp([]string{"seats", "--why"}, stdout, stderr); got != exitOK {
		t.Errorf("exit = %d, want %d (stderr=%q)", got, exitOK, readFile(t, stderr.Name()))
	}
}

// Help still resolves the shipped drivers. This test boundary replaces their
// per-instance host probes before any Fence call, so seat presentation tests
// never execute an operator-installed codex, agy, or sandbox-exec binary.
func installOfflineNestForHelp(t *testing.T) {
	t.Helper()
	prior := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = prior })
	resolveAskLauncher = func(seat, model, effort string, getenv func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
		launcher, resolved, resolvedEffort, err := prior(seat, model, effort, getenv, stderr)
		if c, ok := launcher.(*codexdriver.Driver); ok {
			c.SetVersionProbe(func() string { return "" })
		}
		if g, ok := launcher.(*geminidriver.Driver); ok {
			g.SetVersionProbe(func() string { return "" })
			g.SetNestProber(func() geminidriver.NestProbeResult { return geminidriver.NestProbeResult{} })
		}
		return launcher, resolved, resolvedEffort, err
	}
}
