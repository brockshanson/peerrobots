package copilot

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

func TestAHireOpensWhatPeerListedWhereItsLinksLead(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, link := filepath.Join(root, "real"), filepath.Join(root, "link")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	d := New(Config{Platform: "linux", WorkspaceWrite: true, Environ: func() []string { return []string{"HOME=" + root} }})
	home := scopedHomeIn(t.TempDir())
	if tools := d.jobTools(home, root, "", nil); slices.Contains(tools, real) {
		t.Fatalf("the control failed: %q", tools)
	}
	if tools := d.jobTools(home, root, "", []string{link, filepath.Join(root, "gone")}); !slices.Contains(tools, real) || slices.Contains(tools, link) {
		t.Errorf("opened %q, want %s", tools, real)
	}
}

func TestASignInThatPeerFoundIsClosedToCopilot(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	signIn := filepath.Join(root, "pip.conf")
	if err := os.WriteFile(signIn, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	prev := linuxSandboxStarts
	t.Cleanup(func() { linuxSandboxStarts = prev })
	linuxSandboxStarts = func() bool { return true }
	d := New(Config{Platform: "linux", WorkspaceWrite: true, Environ: func() []string { return []string{"HOME=" + root} }})
	home := &scopedHome{root: t.TempDir()}
	if err := d.writeSandboxPolicy(home, t.TempDir(), &driver.Engagement{CloseAlso: []string{signIn}}); err != nil {
		t.Fatal(err)
	}
	if denied, _ := deniedIn(t, home.root); !slices.Contains(denied, signIn) {
		t.Errorf("denied %q", denied)
	}
	fenced := limitedHire("darwin", copilotVersionMeasured)
	fenced.cfg.Hidden = nil
	if err := os.MkdirAll(filepath.Join(home.root, "Library", "Keychains"), 0o700); err != nil {
		t.Fatal(err)
	}
	f := &jobFence{d: fenced, root: t.TempDir()}
	if err := f.fence(jobPlan{home: home, worktree: t.TempDir(), closed: []string{signIn}}, os.Args[0]); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.paths.Hidden, signIn) {
		t.Errorf("peer's sandbox closes %q", f.paths.Hidden)
	}
}

func TestWhatToolsPrintedIsKept(t *testing.T) {
	result := parseJSONL([]byte(`{"type":"tool.execution_complete","data":{"toolCallId":"1","result":{"content":"cat: /x: No such file"}}}
{"type":"tool.execution_complete","data":{"toolCallId":"2","result":{"content":{"odd":1}}}}
{"type":"tool.execution_complete","data":{"toolCallId":"3","result":{"content":"two"}}}
`), nil)
	if !slices.Equal(result.outputs, []string{"cat: /x: No such file", "two"}) {
		t.Errorf("got %q", result.outputs)
	}
}
