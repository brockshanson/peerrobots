package gemini

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
)

func TestAnAskThatMayReadAnythingOpensOnlyItsProjectToTheFileTool(t *testing.T) {
	for name, tc := range map[string]struct {
		platform, project string
		hire, shut        bool
		allow             []string
		brief             string
	}{
		"macOS":            {platform: "darwin", project: "/w/repo", allow: []string{"read_file(/w/repo)"}, brief: "q"},
		"Linux":            {platform: "linux", project: "/w/repo", allow: []string{"read_file(/w/repo)"}, brief: "Commands cannot open the project"},
		"a pattern":        {platform: "darwin", project: "/w/re*o", brief: "You cannot open the project"},
		"a set":            {platform: "linux", project: "/w/[ab]", brief: "You cannot open the project"},
		"no known project": {platform: "darwin", brief: "q"},
		"a hire":           {platform: "darwin", project: "/w/repo", hire: true, shut: true, brief: "q"},
		"Windows":          {platform: "windows", project: "/w/repo", shut: true, brief: "q"},
	} {
		t.Run(name, func(t *testing.T) {
			stubPlatform(t, tc.platform)
			stubUserTempDirs(t, "/var/folders/ab/cd/T")
			home, ws := t.TempDir(), t.TempDir()
			if err := os.MkdirAll(filepath.Join(home, "Library", "Keychains"), 0o700); err != nil {
				t.Fatal(err)
			}
			d := New(Config{Ask: !tc.hire, WorkspaceWrite: true, RealHome: home, VersionProbe: func() string { return agyVersionMeasured },
				Hidden: func() (hidden.Files, error) { return hidden.Files{Paths: []string{"/w/repo/keys"}}, nil }})
			if d.OpenProject() == tc.shut {
				t.Fatalf("opens it: %v", !tc.shut)
			}
			e := &driver.Engagement{Workdir: &ws}
			if tc.project != "" {
				e.Project = &project.View{Place: project.Place{Dir: tc.project}}
			}
			open, err := d.open(e, ws)
			if err != nil {
				t.Fatal(err)
			}
			if brief := open.tell("q"); !strings.HasPrefix(brief, tc.brief) || !strings.HasSuffix(brief, "q") {
				t.Errorf("told %q", brief)
			}
			sh, err := d.prepareFence(ws)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(sh.Close)
			got := sh.settings(ws)
			if got.AllowNonWorkspaceAccess || !slices.Equal(got.Permissions.Allow, tc.allow) && len(got.Permissions.Allow)+len(tc.allow) > 0 || !slices.Contains(got.Permissions.Deny, "read_file(/w/repo/keys)") {
				t.Errorf("%+v", got)
			}
			blob, err := os.ReadFile(filepath.Join(sh.Root, settingsRelPath))
			if err != nil || strings.Contains(string(blob), "read_file(/w/repo)") != (len(tc.allow) > 0) {
				t.Errorf("agy is told %s %v", blob, err)
			}
		})
	}
}

func TestALimitedAskKeepsItsOwnRules(t *testing.T) {
	d := New(Config{Ask: true, WorkspaceWrite: true})
	d.opensProject, d.jobFence = true, true
	if o := d.openToFileTool(&driver.Engagement{Project: &project.View{Place: project.Place{Dir: "/w/repo"}}}); o.brief != "" || d.fileRule != "" {
		t.Errorf("%+v %q", o, d.fileRule)
	}
}
