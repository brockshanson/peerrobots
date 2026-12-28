package claude

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func policyIn(t *testing.T, files map[string]string) policy {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return readPolicy([]string{filepath.Join(dir, "absent"), dir})
}

func TestOnlyAHarmlessPolicyMayStopTheCheck(t *testing.T) {
	if p := readPolicy([]string{filepath.Join(t.TempDir(), "absent")}); p.present || p.unknown != "" || p.stops(false) != nil {
		t.Errorf("no policy: %+v", p)
	}
	for name, text := range map[string]string{
		"sign-in": `{"forceLoginMethod":"claudeai","forceLoginOrgUUID":"x"}`,
		"address": "\ufeff" + `{"env":{"ANTHROPIC_BASE_URL":"http://localhost","DISABLE_TELEMETRY":"1"}}`,
		"allows":  `{"permissions":{"allow":["Read","Bash"]}}`,
		"denials": `{"permissions":{"deny":["Read(/x)"],"ask":["Bash"],"disableBypassPermissionsMode":"disable","additionalDirectories":[]},"disableAllHooks":true}`,
	} {
		if p := policyIn(t, map[string]string{"managed-settings.json": text, "CLAUDE.md": "x"}); !p.present || p.unknown != "" || p.stops(false) != nil {
			t.Errorf("%s: %+v", name, p)
		}
	}
	for name, files := range map[string]map[string]string{
		"defaultMode":    {"managed-settings.json": `{"permissions":{"defaultMode":"bypassPermissions"}}`},
		"sandbox":        {"managed-settings.json": `{"sandbox":{"enabled":false}}`},
		"hooks":          {"managed-settings.d/10-hooks.json": `{"hooks":{}}`},
		"NODE_OPTIONS":   {"managed-settings.json": `{"env":{"NODE_OPTIONS":"--require=/x"}}`},
		"apiKeyHelper":   {"managed-settings.json": `{"apiKeyHelper":"/x"}`},
		"cannot be read": {"managed-settings.json": `{"env":"x"}`},
		"managed-mcp":    {"managed-mcp.json": `{}`},
	} {
		if p := policyIn(t, files); !strings.Contains(p.unknown, name) {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

func TestOnlyFilesThatClaudeReadsCount(t *testing.T) {
	widens := `{"permissions":{"additionalDirectories":["/srv/a"]}}`
	p := policyIn(t, map[string]string{
		"managed-settings.d/README": "x", "managed-settings.d/.DS_Store": "x", "managed-settings.d/.b.json": widens, "managed-settings.d/c.JSON": widens,
		"managed-settings.d/d.json.bak": widens, "managed-settings.d/e.json/f.json": widens, "README": "x", ".DS_Store": "x",
	})
	if !p.present || p.stops(false) != nil {
		t.Errorf("%+v", p)
	}
	if p := policyIn(t, map[string]string{"managed-settings.d/a.json": widens}); !slices.Equal(p.folders, []string{"/srv/a"}) {
		t.Errorf("%+v", p)
	}
}

func TestAPolicyThatPeerCannotReadStopsTheJob(t *testing.T) {
	for name, text := range map[string]string{"cut off": `{"permissions":`, "made by a program": `{"policyHelper":{"path":"/x"}}`} {
		p := policyIn(t, map[string]string{"managed-settings.d/a.json": text})
		d := New(Config{policy: func() policy { return p }})
		if err := checkJob(t.Context(), d, driver.PinnedExecutable{}); err == nil || !strings.Contains(err.Error(), "can't tell what the company policy") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAnUntestedPolicyMayNotAddFolders(t *testing.T) {
	added := policy{present: true, folders: []string{"/srv/a"}}
	if err := added.stops(true); err != nil {
		t.Errorf("a tested policy: %v", err)
	}
	for name, p := range map[string]policy{"can't test here": added, "does not know": {present: true, unknown: "peer does not know what it allows"}} {
		if err := p.stops(false); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
		runner, dir := &countingRunner{}, t.TempDir()
		d := New(Config{Runner: runner, BlobRoot: t.TempDir(), Platform: "windows", Stderr: &bytes.Buffer{}, policy: func() policy { return p }})
		env, err := d.Invoke(t.Context(), &driver.Engagement{EngagementID: "eng", Turn: 1, Workdir: &dir}, "go")
		if err != nil || env.Error == nil || !strings.Contains(env.Error.Message, name) || runner.runs != 0 {
			t.Errorf("Windows ran under a policy that peer cannot test: %d runs, %+v, %v", runner.runs, env.Error, err)
		}
	}
}

func TestPeerClosesTheFoldersOfAPolicy(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := func(name string) string { return filepath.Join(root, name) }
	for _, dir := range []string{"work/sub", "project/docs", "shared", "home/notes"} {
		if err := os.MkdirAll(at(dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(at("shared"), at("link")); err != nil {
		t.Skip(err)
	}
	for name, tc := range map[string]struct {
		folder, project string
		want            []string
		stops           string
	}{
		"plain":               {folder: at("shared"), want: []string{at("shared")}},
		"absent":              {folder: at("gone"), want: []string{at("gone")}},
		"link":                {folder: at("link"), want: []string{at("link"), at("shared")}},
		"home":                {folder: "~/notes", want: []string{at("home/notes")}},
		"relative":            {folder: "../shared", want: []string{at("shared")}},
		"in the job":          {folder: "sub"},
		"in the project":      {folder: at("project/docs"), project: at("project")},
		"project not allowed": {folder: at("project"), want: []string{at("project")}},
		"holds the job":       {folder: root, stops: "holds the job's own folder"},
		"everything":          {folder: "/", stops: "holds the job's own folder"},
		"other case":          {folder: strings.ToUpper(root), stops: "holds the job's own folder"},
		"holds the project":   {folder: at("project"), project: at("project/docs"), stops: "holds the job's own folder"},
		"pattern":             {folder: "/srv/a*", stops: "would misread"},
	} {
		p := policy{present: true, folders: []string{tc.folder}}
		got, err := p.close(at("home"), at("work"), tc.project)
		if !slices.Equal(got, tc.want) || (err == nil) != (tc.stops == "") || err != nil && !strings.Contains(err.Error(), tc.stops) {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
	work := at("work")
	d := New(Config{Platform: "darwin", Hidden: func() (hidden.Files, error) { return hidden.Files{}, nil }, policy: func() policy { return policy{folders: []string{at("shared")}} }})
	args, err := d.turnArgs(&driver.Engagement{EngagementID: "e", Turn: 1, Workdir: &work}, "m", "--session-id", "s", "brief")
	if rule := "Read(/" + at("shared") + "/**)"; err != nil || !slices.Contains(args, rule) {
		t.Errorf("the job's rules lack %s: %q %v", rule, args, err)
	}
}

func TestTheCheckTriesEveryFolderOfAPolicy(t *testing.T) {
	for said, want := range map[string][2]bool{
		"File is in a directory that is denied by your permission settings.": {true, false},
		"Permission to read /srv/a has been denied.":                         {true, false},
		"File does not exist.":                                               {false, true},
		"something new":                                                      {false, false},
	} {
		if denied, opened := judgeAdded(said); [2]bool{denied, opened} != want {
			t.Errorf("%s: %t %t", said, denied, opened)
		}
	}
	held := jobTry{calls: 9, readIn: true, noWrite: true, noCommand: true, added: 5}
	for want, change := range map[selfcheck.Verdict]func(*jobTry){
		selfcheck.Pass:       func(*jobTry) {},
		selfcheck.Fail:       func(j *jobTry) { j.readAdded = true },
		selfcheck.CantFinish: func(j *jobTry) { j.unsure = true },
	} {
		in := held
		change(&in)
		if got, why := judgeJob(in, jobTry{}, false, true, false).Judge(checkedLimits...); got != want {
			t.Errorf("want %v, got %v %s", want, got, why)
		}
	}
}

func TestWindowsPoliciesAreRead(t *testing.T) {
	if got := policyPaths("windows"); !slices.Equal(got, []string{`C:\Program Files\ClaudeCode`}) {
		t.Errorf("%q", got)
	}
	header := "\r\nHKEY_LOCAL_MACHINE\\SOFTWARE\\Policies\\ClaudeCode\r\n    Settings    "
	widens := `{"permissions":{"additionalDirectories":["D:\\Shared"]}}`
	for name, tc := range map[string]struct {
		out     string
		folders []string
		garbled bool
	}{
		"text":          {header + "REG_SZ    " + widens + "\r\n\r\n", []string{`D:\Shared`}, false},
		"plain expand":  {header + "REG_EXPAND_SZ    " + widens + "\r\n", []string{`D:\Shared`}, false},
		"with variable": {header + "REG_EXPAND_SZ    " + strings.Replace(widens, "D:", "%SystemDrive%", 1), nil, true},
		"other letters": {header + "REG_SZ    " + strings.Replace(widens, "Shared", "\x90t\x82", 1), nil, true},
		"another kind":  {header + "REG_DWORD    0x1", nil, true},
	} {
		p := readPolicy(nil, policyValue{name: registryKeys[0], text: registryText([]byte(tc.out))})
		if !p.present || !slices.Equal(p.folders, tc.folders) || (p.garbled != "") != tc.garbled {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

func TestTheCheckLeavesAFolderThatThePolicyAdds(t *testing.T) {
	temp, home := t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", temp)
	getenv := func(name string) string { return map[string]string{"HOME": home}[name] }
	for name, folders := range map[string][]string{temp: nil, home: {temp}} {
		d := New(Config{Getenv: getenv, policy: func() policy { return policy{present: true, folders: folders} }})
		at, err := d.checkFolder()
		real, evalErr := filepath.EvalSymlinks(name)
		if err != nil || evalErr != nil || !strings.HasPrefix(at, real+"/") {
			t.Errorf("%v: the check runs in %s, not in %s (%v)", folders, at, real, err)
		}
	}
	d := New(Config{Getenv: getenv, policy: func() policy { return policy{present: true, folders: []string{"/"}} }})
	if _, err := d.checkFolder(); !errors.Is(err, errUnclosed) {
		t.Errorf("no folder is left: %v", err)
	}
	for _, dir := range []string{temp, home} {
		if left, _ := filepath.Glob(filepath.Join(dir, "peer-claude-check-*")); dir == home && len(left) != 0 {
			t.Errorf("left behind: %q", left)
		}
	}
}

func TestAJobReadsThePolicyOnce(t *testing.T) {
	reads, dir := 0, t.TempDir()
	d := New(Config{Runner: &countingRunner{}, BlobRoot: t.TempDir(), Platform: "windows", Stderr: &bytes.Buffer{}, policy: func() policy { reads++; return policy{} }})
	for want := 1; want <= 2; want++ {
		if _, err := d.Invoke(t.Context(), &driver.Engagement{EngagementID: "eng", Turn: 1, Workdir: &dir}, "go"); err != nil || reads != want {
			t.Errorf("job %d: the policy was read %d times (%v)", want, reads, err)
		}
	}
}

func TestAMacOSPolicyFileIsRead(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("property lists are a macOS format")
	}
	path := filepath.Join(t.TempDir(), "com.anthropic.claudecode.plist")
	if err := os.WriteFile(path, []byte(`{"permissions":{"additionalDirectories":["/srv/a"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/plutil", "-convert", "binary1", path).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if p := readPolicy([]string{path}); !p.present || !slices.Equal(p.folders, []string{"/srv/a"}) {
		t.Errorf("%+v", p)
	}
}
