package main

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func renderedHelp(t *testing.T, topic string) string {
	t.Helper()
	installOfflineNestForHelp(t)
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"help", topic, "--long"}, out, errout); code != exitOK {
		t.Fatalf("help %s exit=%d stderr=%s", topic, code, readFile(t, errout.Name()))
	}
	return readFile(t, out.Name())
}

func TestHelpFenceModesMatchCanonicalSchema(t *testing.T) {
	raw, err := os.ReadFile("../../schemas/fence-request.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Defs map[string]struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	body := renderedHelp(t, "fences")
	for _, slat := range []string{"fs", "ledger", "net", "services", "secrets"} {
		re := regexp.MustCompile(`(?m)^  ` + slat + ` +([^\n]+)$`)
		match := re.FindStringSubmatch(body)
		if len(match) != 2 {
			t.Fatalf("missing modes for %s", slat)
		}
		got := strings.Split(match[1], " | ")
		want := schema.Defs[slat+"_slat"].Properties["mode"].Enum
		if len(want) == 0 || !reflect.DeepEqual(got, want) {
			t.Errorf("%s help=%v schema=%v", slat, got, want)
		}
	}
}

func TestHelpClaudeCapabilityKeepsRequest(t *testing.T) {
	if !claude.New(claude.Config{}).NoFSWriteTool() {
		t.Fatal("Claude tool roster now permits writes; revisit help")
	}
	if got := engage.DefaultAskRequest()["fs"]; got != "worktree" {
		t.Fatalf("actual ask request fs=%s", got)
	}
	if !strings.Contains(renderedHelp(t, "fences"), "no write-capable tool") {
		t.Error("fences lost capability explanation")
	}
	if !strings.Contains(renderedHelp(t, "hire"), "A Claude hire needs a token") {
		t.Error("hire does not say what a Claude hire needs")
	}
	if !strings.Contains(renderedHelp(t, "fences"), "Claude receives the same fs=worktree ask request") {
		t.Fatal("help changed request instead of explaining capability")
	}
}

func TestHelpVersionMatchesEmittedComponents(t *testing.T) {
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if runVersion([]string{"--components", "--json"}, out, errout) != exitOK {
		t.Fatal(readFile(t, errout.Name()))
	}
	var report struct {
		Components map[string]json.RawMessage `json:"components"`
	}
	if err := json.Unmarshal([]byte(readFile(t, out.Name())), &report); err != nil {
		t.Fatal(err)
	}
	var notes map[string]string
	if err := json.Unmarshal(report.Components["host_bridge_notes"], &notes); err != nil {
		t.Fatal(err)
	}
	codexNote, ok := notes["codex"]
	if !ok || !strings.Contains(codexNote, "checked-in marketplace tree at integrations/codex/") || !strings.Contains(codexNote, "rather than through peer plugin emit") {
		t.Fatalf("Codex shipped route missing from actual component notes: %v", notes)
	}
	for _, note := range notes {
		for _, internal := range []string{"pluginpkg", "internal/peer/", ".Emit"} {
			if strings.Contains(note, internal) {
				t.Errorf("actual component delivery note exposes %s: %s", internal, note)
			}
		}
	}
	body := renderedHelp(t, "version")
	match := regexp.MustCompile(`(?s)COMPONENTS\n(.*?)\n\n`).FindStringSubmatch(body)
	if len(match) != 2 {
		t.Fatal("help has no component key inventory")
	}
	keys := strings.Fields(strings.NewReplacer(",", "", "(optional)", "").Replace(match[1]))
	got := map[string]bool{}
	for _, key := range keys {
		got[key] = true
	}
	if len(got) != len(report.Components) {
		t.Fatalf("listed=%v emitted=%v", got, report.Components)
	}
	for key := range report.Components {
		if !got[key] {
			t.Errorf("emitted key %s not listed", key)
		}
	}
	for _, group := range []string{"schemas", "adapters"} {
		var values map[string]string
		if err := json.Unmarshal(report.Components[group], &values); err != nil {
			t.Fatal(err)
		}
		if group == "schemas" {
			listed := regexp.MustCompile(`(?m)^  schemas +(.+)$`).FindStringSubmatch(body)
			if len(listed) != 2 {
				t.Fatal("missing schema inventory")
			}
			names := strings.Split(listed[1], ", ")
			if len(names) != len(values) {
				t.Fatalf("help schemas=%v emitted=%v", names, values)
			}
			for _, name := range names {
				if _, ok := values[name]; !ok {
					t.Errorf("help promises absent schema %s", name)
				}
			}
		} else {
			for name := range values {
				if !strings.Contains(body, "  adapters      "+name) {
					t.Errorf("missing adapter %s", name)
				}
			}
		}
	}
	if !strings.Contains(body, "what is installed on a host, run\n  peer-setup detect") {
		t.Fatal("compiled-in/installed distinction lost")
	}
}

func TestHelpDetachedReceiptUsesRecoveryVerbs(t *testing.T) {
	l, out, errout, _ := askJSONHarness(t, "success")
	old := startAskWorkerProcess
	t.Cleanup(func() { startAskWorkerProcess = old })
	spawns := 0
	startAskWorkerProcess = func(*exec.Cmd) error { spawns++; return nil }
	if code := runAsk([]string{"codex", "brief", "--detach", "--json"}, out, errout); code != exitOK {
		t.Fatalf("detach exit=%d %s", code, readFile(t, errout.Name()))
	}
	receipt := oneAskJSONObject(t, readFile(t, out.Name()))
	id, ok := receipt["engagement_id"].(string)
	if !ok || id == "" || spawns != 1 || l.calls != 0 {
		t.Fatalf("receipt=%v spawns=%d provider=%d", receipt, spawns, l.calls)
	}
	body := renderedHelp(t, "ask")
	// The timeout section also names result: it cannot certify the separate
	// recovery instructions attached to --detach.
	_, afterDetach, hasDetach := strings.Cut(body, "\n  --detach ")
	detachBlock, _, hasTimeout := strings.Cut(afterDetach, "\n  --timeout ")
	if !hasDetach || !hasTimeout {
		t.Fatalf("cannot locate --detach flag block before --timeout:\n%s", body)
	}
	for _, verb := range []string{"wait", "result"} {
		if !strings.Contains(detachBlock, `"peer `+verb+` <id>"`) {
			t.Errorf("--detach flag block missing %s:\n%s", verb, detachBlock)
		}
	}
	if strings.Contains(detachBlock, "peer status") {
		t.Fatalf("--detach flag block claims status reads the answer:\n%s", detachBlock)
	}
	waitOut, waitErr := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"wait", id, "--timeout", "1ms"}, waitOut, waitErr); code != exitWaitTimeout {
		t.Fatalf("receipt wait=%d stderr=%s", code, readFile(t, waitErr.Name()))
	}
	resultOut, resultErr := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"result", id}, resultOut, resultErr); code != exitTransactionError {
		t.Fatalf("pending result=%d", code)
	}
	if !strings.Contains(readFile(t, resultErr.Name()), "is still running") {
		t.Fatalf("result did not recognize pending receipt: %s", readFile(t, resultErr.Name()))
	}
}

func TestHelpPublicWordingAndShippedReference(t *testing.T) {
	for _, topic := range []string{"ask", "hire", "fences", "version", "seats"} {
		body := renderedHelp(t, topic)
		for _, internal := range []string{"internal/peer/", "engage.DefaultAskRequest", "askseat.", "pluginpkg."} {
			if strings.Contains(body, internal) {
				t.Errorf("%s exposes %s", topic, internal)
			}
		}
	}
	root := filepath.Join("..", "..")
	// Private curation policy is exercised by internal/snapshot's exported-tree
	// regression. Public tests require the actual shipped files without importing
	// the publication tool, which is deliberately absent from a source release.
	body := renderedHelp(t, "version")
	refs := regexp.MustCompile(`[a-z][a-z/-]*\.md`).FindAllString(body, -1)
	if len(refs) == 0 {
		t.Fatal("version help promised reference disappeared; choose self-contained explanation explicitly")
	}
	for _, ref := range refs {
		raw, err := os.ReadFile(filepath.Join(root, ref))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "## The release gate") {
			t.Errorf("%s lacks promised section", ref)
		}
	}
	readme, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(readme)
	for _, phrase := range []string{"local record", "shared Beads issue ledger"} {
		if !strings.Contains(text, phrase) {
			t.Errorf("README lost distinction %q", phrase)
		}
	}
	flat := strings.Join(strings.Fields(text), " ")
	for _, phrase := range []string{"By default, a hire can read its worktree, the Git history, your installed programs", "Nothing is redacted", "Never commit `.peerrobots/`"} {
		if !strings.Contains(flat, phrase) {
			t.Errorf("README lost the warning %q", phrase)
		}
	}
	if strings.Contains(text, "seat sees only") || !strings.Contains(strings.Join(strings.Fields(renderedHelp(t, "fences")), " "), "A hire reads its worktree, the Git history, installed programs, package caches and the project's installed dependencies") {
		t.Error("README or fence help implies a seat cannot read beyond its brief")
	}
	if strings.Contains(text, "the whole engage path") {
		t.Fatal("README exposes implementation package as explanation")
	}
}

type helpArtifactLauncher struct {
	*askJSONTestLauncher
	noWrite     bool
	enforcement fence.Enforcement
}

func (l *helpArtifactLauncher) NoFSWriteTool() bool { return l.noWrite }
func (l *helpArtifactLauncher) Fence(req fence.Request) (fence.Profile, error) {
	p, err := l.askJSONTestLauncher.Fence(req)
	if err != nil {
		return p, err
	}
	fs := p[fence.SlatFS]
	fs.Enforcement = l.enforcement
	p[fence.SlatFS] = fs
	return p, nil
}
func TestHelpAssignedFileMatchesCapabilityAndEnforcement(t *testing.T) {
	body := renderedHelp(t, "ask")
	for _, phrase := range []string{"write-capable agent whose write limit is enforced", "harvest_output_missing", "For other agents the answer is the CLI's own output"} {
		if !strings.Contains(body, phrase) {
			t.Errorf("ask help lost qualification %q", phrase)
		}
	}
	for _, tc := range []struct {
		name        string
		noWrite     bool
		enforcement fence.Enforcement
		want        int
	}{
		{"no_write_enforced", true, fence.Enforced, exitOK},
		{"write_honor", false, fence.Honor, exitOK},
		{"write_enforced_missing_file", false, fence.Enforced, exitProviderFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, out, errout, _ := askJSONHarness(t, "success")
			l := &helpArtifactLauncher{askJSONTestLauncher: base, noWrite: tc.noWrite, enforcement: tc.enforcement}
			resolveAskLauncher = func(_ string, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
				return l, model, effort, nil
			}
			args := []string{"codex", "help-artifact-control", "--json"}
			if tc.enforcement == fence.Honor {
				args = append(args, "--unfenced", "--confirm-unfenced")
			}
			if code := runAsk(args, out, errout); code != tc.want {
				t.Fatalf("exit=%d want=%d stderr=%s", code, tc.want, readFile(t, errout.Name()))
			}
			got := oneAskJSONObject(t, readFile(t, out.Name()))
			if base.calls != 1 {
				t.Fatalf("provider calls=%d", base.calls)
			}
			if tc.want == exitOK {
				answer, ok := got["response_text"].(string)
				if !ok || !strings.HasSuffix(answer, "help-artifact-control") || got["digest_verified"] != true {
					t.Fatalf("capture=%v", got)
				}
				hasPreamble := strings.Contains(answer, "ASSIGNED OUTPUT PATH")
				wantPreamble := !tc.noWrite && tc.enforcement == fence.Enforced
				if hasPreamble != wantPreamble {
					t.Fatalf("file instruction=%v want=%v noWrite=%v enforcement=%s answer=%s", hasPreamble, wantPreamble, tc.noWrite, tc.enforcement, answer)
				}
			} else {
				errObj, ok := got["error"].(map[string]interface{})
				if !ok || errObj["code"] != "harvest_output_missing" {
					t.Fatalf("missing-file control=%v", got)
				}
			}
		})
	}
}
