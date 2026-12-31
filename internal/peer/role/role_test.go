package role

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const criticText = `---
name: my-critic
description: Finds faults.
needs: [scratch, commands]
limits:
  read: anything
  write: scratch
  web: off
  net: none
  services: none
  ledger: none
  secrets: none
---
Look hard.
`

func TestParseReadsOffAndNoneAsText(t *testing.T) {
	r, err := Parse([]byte(criticText))
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Limits.Summary(); got != "read=anything write=scratch web=off net=none services=none ledger=none secrets=none" {
		t.Fatalf("limits = %s", got)
	}
	if !slices.Equal(r.Needs, []string{"commands", "scratch"}) || r.Persona != "Look hard." {
		t.Fatalf("needs=%v persona=%q", r.Needs, r.Persona)
	}
}

func TestParseRefusesAnythingItDoesNotKnow(t *testing.T) {
	replace := func(old, new string) string { return strings.Replace(criticText, old, new, 1) }
	cases := map[string]struct{ text, want string }{
		"unknown key":        {replace("needs:", "budget: 3\nneeds:"), `unknown key "budget"`},
		"duplicate key":      {replace("needs:", "name: other\nneeds:"), `"name" is given twice`},
		"duplicate limit":    {replace("  web: off", "  web: off\n  web: on"), `"web" is given twice`},
		"missing limit":      {replace("  ledger: none\n", ""), "limits not stated: ledger"},
		"unknown limit":      {replace("  web: off", "  web: off\n  gpu: none"), `unknown limit "gpu"`},
		"unknown value":      {replace("write: scratch", "write: some"), `write: unknown value "some"`},
		"path as read":       {replace("read: anything", "read: /tmp"), `read: unknown value "/tmp"`},
		"empty value":        {replace("net: none", "net:"), `net: unknown value ""`},
		"list as value":      {replace("read: anything", "read: [worktree]"), "read must be plain text"},
		"alias as value":     {replace("  web: off\n  net: none", "  web: &x off\n  net: *x"), "net must be plain text"},
		"merge key":          {replace("  web: off", "  <<: {web: off}"), `unknown limit "<<"`},
		"search, no read":    {strings.NewReplacer("web: off", "web: on", "  read: anything\n", "").Replace(criticText), "limits not stated: read; a role with web: on"},
		"sites, no secrets":  {strings.NewReplacer("net: none", "net: [go.dev]", "  secrets: none\n", "").Replace(criticText), "limits not stated: secrets; a role with web: on"},
		"unknown need":       {replace("commands]", "gpu]"), `unknown need "gpu"`},
		"needs not a list":   {replace("[scratch, commands]", "scratch"), "needs must be a list"},
		"missing needs":      {replace("needs: [scratch, commands]\n", ""), "needs is missing"},
		"bad name":           {replace("my-critic", "My_Critic"), "use lowercase letters"},
		"empty description":  {replace("Finds faults.", `""`), "description must be one line"},
		"empty persona":      {replace("Look hard.", ""), "persona"},
		"no front matter":    {"Look hard.\n", "must start with a --- line"},
		"unclosed":           {strings.Replace(criticText, "\n---\nLook", "\nLook", 1), "no closing --- line"},
		"NUL":                {criticText + "\x00", "UTF-8"},
		"not UTF-8":          {criticText + "\xff", "UTF-8"},
		"larger than a file": {criticText + strings.Repeat("x", maxFileBytes), "larger than"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(c.text))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, want it to contain %q", err, c.want)
			}
		})
	}
}

func TestDigestCoversLimitsAndWordsButNotLayout(t *testing.T) {
	sha := func(text string) string {
		t.Helper()
		r, err := Parse([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return r.SHA256
	}
	base := sha(criticText)
	for _, same := range []string{
		strings.ReplaceAll(criticText, "\n", "\r\n"),
		strings.Replace(criticText, "[scratch, commands]", "[commands, scratch]", 1),
		strings.Replace(criticText, "web: off", `web: "off" # none today`, 1),
	} {
		if sha(same) != base {
			t.Errorf("a layout change altered the digest:\n%s", same)
		}
	}
	for _, other := range []string{
		strings.Replace(criticText, "write: scratch", "write: none", 1),
		strings.Replace(criticText, "Look hard.", "Look harder.", 1),
		strings.Replace(criticText, "[scratch, commands]", "[]", 1),
	} {
		if sha(other) == base {
			t.Errorf("a changed role kept its digest:\n%s", other)
		}
	}
}

func TestLoadedTextGivesTheSameRoleBack(t *testing.T) {
	for _, name := range Builtin() {
		r, err := Load("", name)
		if err != nil {
			t.Fatal(err)
		}
		again, err := Parse([]byte(r.Text))
		if err != nil || again.SHA256 != r.SHA256 {
			t.Fatalf("%s: reparse gave %v, %v", name, again, err)
		}
	}
}

func writeRole(t *testing.T, dir, name, text string) string {
	t.Helper()
	path := filepath.Join(dir, "roles", name+".md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadFindsOwnRolesAndKeepsBuiltinNames(t *testing.T) {
	dir := t.TempDir()
	path := writeRole(t, dir, "my-critic", criticText)
	writeRole(t, dir, "critic", strings.Replace(criticText, "my-critic", "critic", 1))
	writeRole(t, dir, "renamed", criticText)
	writeRole(t, dir, "verifier", strings.Replace(criticText, "my-critic", "verifier", 1))
	if r, err := Load(dir, "my-critic"); err != nil || r.Source != path {
		t.Fatalf("role = %+v, %v", r, err)
	}
	if r, err := Load(dir, "critic"); err != nil || r.Source != "built in" || r.Persona == "Look hard." {
		t.Fatalf("a file replaced a built-in role: %+v, %v", r, err)
	}
	for name, want := range map[string]string{
		"renamed":   "must match the file name",
		"verifier":  "reserved",
		"absent":    filepath.Join(dir, "roles", "absent.md"),
		"../secret": "use lowercase letters",
	} {
		if _, err := Load(dir, name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error = %v, want %q", name, err, want)
		}
	}
}

const openPolicy = "read: anything\nwrite: worktree\nweb: off\nnet: none\nservices: none\nledger: write\nsecrets: none\n"

func TestPolicyThatDoesNotLoadIsAnError(t *testing.T) {
	write := func(text string) string {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "policy.yaml"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	if p, err := LoadPolicy(t.TempDir()); p != nil || err != nil {
		t.Fatalf("no file: %v, %v", p, err)
	}
	if p, err := LoadPolicy(write(openPolicy)); err != nil || p["ledger"] != "write" {
		t.Fatalf("good file: %v, %v", p, err)
	}
	short := strings.NewReplacer("read: anything\n", "", "secrets: none\n", "").Replace(openPolicy)
	if p, err := LoadPolicy(write(short)); err != nil || p["read"] != "" || p["write"] != "worktree" {
		t.Fatalf("a file without read: %v, %v", p, err)
	}
	for _, text := range []string{"", "write: scratch\n", openPolicy + "extra: 1\n", openPolicy + "---\n" + openPolicy, "- read\n", "\t"} {
		_, err := LoadPolicy(write(text))
		var load *LoadError
		if !errors.As(err, &load) {
			t.Errorf("%q: error = %v, want a load error", text, err)
		}
	}
	if runtime.GOOS != "windows" {
		dir := t.TempDir()
		if err := os.Symlink(filepath.Join(dir, "gone"), filepath.Join(dir, "policy.yaml")); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadPolicy(dir); err == nil {
			t.Error("a dangling policy link read as no policy")
		}
	}
}

func fullReach() Reach {
	return Reach{Seat: "codex", Verb: "hire", Commands: true, Bounds: map[string]Bound{
		"read": {Word: "anything", Held: true}, "write": {Word: "worktree", Held: true}, "web": {Word: "off", Held: true}, "net": {Word: "none", Held: true},
		"services": {Word: "none", Held: true}, "ledger": {Word: "write", Held: true}, "secrets": {Word: "none", Held: true},
	}}
}

func TestCheckRefusesEachLimitThatIsPassedOrNotHeld(t *testing.T) {
	builder, err := Load("", "builder")
	if err != nil {
		t.Fatal(err)
	}
	if got := Check(builder, nil, fullReach()); got != nil {
		t.Fatalf("builder on a hire: %v", got)
	}
	builder.Limits["read"], builder.Limits["secrets"] = "anything", "anything"
	for _, name := range LimitNames() {
		words := limitWords(name)
		if at := rank(name, builder.Limits[name]); at < len(words)-1 {
			wider := fullReach()
			wider.Bounds[name] = Bound{Word: words[at+1], Held: true}
			if got := Check(builder, nil, wider); got == nil || got.Code != CodeLimitNotHeld || got.Subject != name {
				t.Errorf("%s reaching %s: %v", name, words[at+1], got)
			}
			loose := fullReach()
			loose.Bounds[name] = Bound{Word: builder.Limits[name], Held: false}
			if got := Check(builder, nil, loose); got == nil || got.Subject != name {
				t.Errorf("%s not enforced: %v", name, got)
			}
			missing := fullReach()
			delete(missing.Bounds, name)
			if got := Check(builder, nil, missing); got == nil || got.Subject != name {
				t.Errorf("%s not reported: %v", name, got)
			}
		}
	}
}

func TestCheckOrderPolicyThenReachThenNeeds(t *testing.T) {
	builder, _ := Load("", "builder")
	policy := Limits{}
	for k, v := range builder.Limits {
		policy[k] = v
	}
	if got := Check(builder, policy, fullReach()); got != nil {
		t.Fatalf("equal policy refused: %v", got)
	}
	policy["write"] = "scratch"
	if got := Check(builder, policy, fullReach()); got == nil || got.Code != CodeOverPolicy {
		t.Fatalf("got %v", got)
	}
	if got := Check(nil, policy, fullReach()); got == nil || got.Code != CodePolicyNotHeld || got.Subject != "write" {
		t.Fatalf("a launch with no role passed a tighter policy: %v", got)
	}
	idle := fullReach()
	idle.Commands = false
	if got := Check(builder, nil, idle); got == nil || got.Code != CodeNeedUnmet || got.Subject != "commands" {
		t.Fatalf("got %v", got)
	}
}

func TestDirSkipsOnlyAnInjectedEmptyWorld(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	empty := func(string) string { return "" }
	if dir, err := Dir(empty); dir != "" || err != nil {
		t.Fatalf("injected empty lookup: %q, %v", dir, err)
	}
	for _, k := range []string{"XDG_CONFIG_HOME", "HOME", "USERPROFILE", "APPDATA"} {
		t.Setenv(k, "")
	}
	if runtime.GOOS != "windows" {
		if dir, err := Dir(os.Getenv); err == nil {
			t.Fatalf("a process with no home read as having no policy: %q", dir)
		}
	}
}

func TestARefusalSaysHowToGetBackToATestedVersion(t *testing.T) {
	r, err := Load("", "critic")
	if err != nil {
		t.Fatal(err)
	}
	reach := Reach{Seat: "gemini", Verb: "ask", Advice: "Run agy update"}
	if got := Check(r, nil, reach); got == nil || !strings.HasSuffix(got.Reason, "; Run agy update") {
		t.Errorf("got %v", got)
	}
}

func TestBuiltInRolesLeaveReadAndSecretsToThePolicy(t *testing.T) {
	for _, name := range []string{"critic", "builder"} {
		r, err := Load("", name)
		if err != nil {
			t.Fatal(err)
		}
		for _, limit := range []string{"read", "secrets"} {
			if got := r.Limits[limit]; got != "" {
				t.Errorf("%s states %s: %s; leave it to policy.yaml, so that no policy refuses the role", name, limit, got)
			}
		}
	}
}

func TestHireReadsIsAListInPolicyAlone(t *testing.T) {
	whole := "/srv/x"
	if runtime.GOOS == "windows" {
		whole = "C:/srv/x"
	}
	for text, want := range map[string]string{
		"hire_reads: [~/lib, " + whole + "]\n":                 "",
		"hire_reads: [~/lib, " + whole + "]\nread: anything\n": "",
		"hire_reads: [~/lib]\nread: worktree\n":                "take one of them out",
		"hire_reads: [~/lib]\nread: project\n":                 "take one of them out",
		"hire_reads: ~/lib\n":                                  "must be a list",
		"hire_reads: [lib]\n":                                  "must be a whole path",
		"hire_reads: ['~/**/lib']\n":                           "without a pattern",
		"read: build\n":                                        `unknown value "build"; use worktree, project, anything`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "policy.yaml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := LoadHireReads(dir)
		if want != "" {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%q: %v", text, err)
			}
		} else if err != nil || !slices.Equal(got, []string{"~/lib", whole}) {
			t.Errorf("%q: %q, %v", text, got, err)
		}
		if limits, err := LoadLimits(filepath.Join(dir, "policy.yaml")); strings.HasPrefix(text, "hire_reads") && (err == nil || limits != nil) {
			t.Errorf("a caller's limits took %q", text)
		}
	}
}
