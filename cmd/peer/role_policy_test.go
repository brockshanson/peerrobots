package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

type limitingLauncher struct{ roleTestLauncher }

func (l *limitingLauncher) CanLimitReads() bool    { return true }
func (l *limitingLauncher) LimitReads() bool       { return true }
func (l *limitingLauncher) CanLimitJobReads() bool { return true }
func (l *limitingLauncher) LimitJobReads() bool    { return true }
func (l *limitingLauncher) LimitSecrets() bool     { return true }

var policySample = regexp.MustCompile(`(?m)^( *)read: .*\n(?:^ *(?:write|web|net|services|ledger|secrets): .*\n){5}`)

var readmePolicy = regexp.MustCompile("(?m)^```yaml\n(read: .*\n)()```")

func recommendedPolicies(t *testing.T) map[string]string {
	t.Helper()
	_, help, _ := runPeer(t, "help", "role", "--long")
	found := map[string]string{}
	for name, text := range map[string]string{
		"README":     readDoc(t, "README.md"),
		"roles page": readDoc(t, "docs/reference/roles.md"),
		"help":       help,
	} {
		sample := policySample.FindStringSubmatch(text)
		if name == "README" {
			if sample = readmePolicy.FindStringSubmatch(text); sample != nil {
				sample = sample[1:]
			}
		}
		if sample == nil {
			t.Fatalf("no policy found in the %s", name)
		}
		policy := strings.ReplaceAll("\n"+sample[0], "\n"+sample[1], "\n")[1:]
		found[name] = policy
		found[name+", no secrets"] = policy + "secrets: none\n"
		found[name+", web on"] = strings.Replace(policy, "web: off", "web: on", 1)
	}
	return found
}

func readDoc(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestBuiltInRolesRunUnderEveryPolicyWeRecommend(t *testing.T) {
	policies := recommendedPolicies(t)
	starts, _ := roleHarness(t, false)
	resolver := func(reach driver.LaunchReach) func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
			return &limitingLauncher{roleTestLauncher{seat: driver.SeatID(seat), reach: reach, starts: starts}}, model, effort, nil
		}
	}
	resolveAskLauncher = resolver(driver.LaunchReach{RunsCommands: true})
	resolveHireLauncher = resolver(driver.LaunchReach{WritesWorkdir: true, RunsCommands: true})
	for from, policy := range policies {
		writeConfigFile(t, "policy.yaml", policy)
		for _, name := range role.Builtin() {
			builtin, err := role.Load("", name)
			if err != nil {
				t.Fatal(err)
			}
			_, out, errout := runPeer(t, "role", "check", name, "--json")
			var got roleCheckOutput
			if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Fits) == 0 {
				t.Fatalf("%s under the %s: %v %s %s", name, from, err, out, errout)
			}
			searchIsOff := builtin.SearchesWeb() && got.Policy["web"] == "off"
			for _, f := range got.Fits {
				if searchIsOff && (f.Code != role.CodeOverPolicy || !strings.HasSuffix(f.Reason, "set web: on in policy.yaml")) {
					t.Errorf("%s under the %s: %+v, want the line to change", name, from, f)
				}
				if !searchIsOff && f.Code == role.CodeOverPolicy {
					t.Errorf("%s is refused by the %s policy: %s", name, from, f.Reason)
				}
			}
			if !builtin.SearchesWeb() && runsOn(got.Fits) == "" {
				t.Errorf("%s runs nowhere under the %s policy: %+v", name, from, got.Fits)
			}
		}
	}
}

func TestAPolicySavedWithTheRolesIsReported(t *testing.T) {
	starts, _ := roleHarness(t, false)
	const warning = "policy.yaml is ignored; peer reads the policy only from "
	commands := [][]string{{"role", "list"}, {"role", "show", "critic"}, {"role", "check", "critic", "--json"}, {"help", "seats"}, {"ask", "codex", "question"}}
	for _, args := range commands {
		if _, out, errout := runPeer(t, args...); strings.Contains(out+errout, warning) {
			t.Errorf("%v warns about nothing: %s%s", args, out, errout)
		}
	}
	writeConfigFile(t, "roles/policy.yaml", "read: worktree\n")
	*starts = 0
	for _, args := range commands {
		code, out, errout := runPeer(t, args...)
		where := errout
		if args[0] == "help" {
			where = out
		}
		if code != exitOK || strings.Count(where, warning) != 1 || strings.Contains(out, warning) && args[0] != "help" {
			t.Errorf("%v exit %d must warn once: %s\n%s", args, code, out, errout)
		}
	}
	if *starts != 1 {
		t.Errorf("the ask started %d times", *starts)
	}
}

func TestALimitLeftOutIsShownWithItsSource(t *testing.T) {
	roleHarness(t, false)
	for policy, want := range map[string][]string{
		"":                    {"read is project for an ask", "(default)", "secrets is none for Codex"},
		"read: worktree\n":    {"read is worktree (policy.yaml)", "secrets is none for Codex", "(default)"},
		"secrets: anything\n": {"read is project for an ask", "secrets is anything (policy.yaml)"},
	} {
		if policy != "" {
			writeConfigFile(t, "policy.yaml", policy)
		}
		_, check, _ := runPeer(t, "role", "check", "critic")
		code, shown, note := runPeer(t, "role", "show", "critic")
		if builtin, err := role.Load("", "critic"); err != nil || code != exitOK || shown != builtin.Text {
			t.Errorf("show exit %d changed the role's text: %q", code, shown)
		}
		for _, text := range want {
			if flat := strings.Join(strings.Fields(check), " "); !strings.Contains(flat, text) {
				t.Errorf("policy %q: check lacks %q:\n%s", policy, text, check)
			}
			if !strings.Contains(note, text) {
				t.Errorf("policy %q: show lacks %q: %s", policy, text, note)
			}
		}
		os.Remove(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "peerrobots", "policy.yaml"))
	}
}
