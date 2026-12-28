package codex

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
)

type trustWritingRunner struct {
	fakeRunner
	configPath string
	root       string
	mutate     func(before string) string
	sawStanza  bool
}

func tomlBasicString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

func (r *trustWritingRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, tap *provstream.Tap, pidCB func(int)) ([]byte, error) {
	b, _ := os.ReadFile(r.configPath)
	next := string(b)
	if r.mutate != nil {
		next = r.mutate(next)
	} else {
		next += "\n[projects." + tomlBasicString(r.root) + "]\ntrust_level = \"trusted\"\n"
	}
	if err := os.WriteFile(r.configPath, []byte(next), 0o600); err != nil {
		return nil, err
	}
	got, _ := os.ReadFile(r.configPath)
	r.sawStanza = strings.Contains(string(got), `trust_level = "trusted"`)
	return r.fakeRunner.Run(ctx, name, args, dir, env, stderrW, tap, pidCB)
}

func invokeWithTrustWriter(t *testing.T, before string, writeFile bool, mutate func(string, string) string) (after string, existsAfter bool, stderr string) {
	t.Helper()
	home := t.TempDir()
	cfg := filepath.Join(home, "config.toml")
	if writeFile {
		if err := os.WriteFile(cfg, []byte(before), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	work := filepath.Join(root, "sub")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	r := &trustWritingRunner{configPath: cfg, root: root}
	if mutate != nil {
		r.mutate = func(b string) string { return mutate(b, root) }
	}
	var errBuf bytes.Buffer
	d := New(Config{Runner: r, WorkspaceWrite: true, BlobRoot: t.TempDir(), CodexHome: home, Stderr: &errBuf})
	e := &driver.Engagement{EngagementID: "e1", Turn: 1, Workdir: &work}
	env, err := d.Invoke(context.Background(), e, "do a thing")
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if env.Status != "success" {
		t.Fatalf("status %q: %v", env.Status, env.Error)
	}
	if !r.sawStanza {
		t.Fatal("positive control: the simulated codex write never landed, so a clean file proves nothing")
	}
	b, rerr := os.ReadFile(cfg)
	if rerr == nil {
		return string(b), true, errBuf.String()
	}
	return "", false, errBuf.String()
}

func TestTrustGuard_RevertsAddedGrantByteExact(t *testing.T) {
	before := "model = \"x\"\n\n[projects.\"/Users/someone/repo\"]\ntrust_level = \"trusted\"\n"
	after, ok, stderr := invokeWithTrustWriter(t, before, true, nil)
	if !ok || after != before {
		t.Fatalf("config.toml not restored byte-exact:\n--- want\n%s--- got\n%s", before, after)
	}
	if stderr != "" {
		t.Fatalf("unexpected stderr: %q", stderr)
	}
}

func TestTrustGuard_RemovesFileCodexCreated(t *testing.T) {
	_, ok, _ := invokeWithTrustWriter(t, "", false, nil)
	if ok {
		t.Fatal("config.toml did not exist before the run; the guard should remove the file codex created for the grant alone")
	}
}

func TestTrustGuard_RestoresExplicitUntrusted(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, "config.toml")
	root := t.TempDir()
	before := "[projects." + tomlBasicString(root) + "]\ntrust_level = \"untrusted\"\n"
	if err := os.WriteFile(cfg, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &trustWritingRunner{configPath: cfg, root: root, mutate: func(b string) string {
		return strings.Replace(b, `"untrusted"`, `"trusted"`, 1)
	}}
	d := New(Config{Runner: r, WorkspaceWrite: true, BlobRoot: t.TempDir(), CodexHome: home, Stderr: &bytes.Buffer{}})
	if _, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "e1", Turn: 1, Workdir: &root}, "x"); err != nil {
		t.Fatal(err)
	}
	if !r.sawStanza {
		t.Fatal("positive control failed")
	}
	got, _ := os.ReadFile(cfg)
	if string(got) != before {
		t.Fatalf("explicit untrusted not restored:\n%s", got)
	}
}

func TestTrustGuard_PreservesConcurrentUnrelatedEdits(t *testing.T) {
	before := "model = \"x\"\n"
	after, _, _ := invokeWithTrustWriter(t, before, true, func(b, root string) string {
		return strings.Replace(b, `model = "x"`, `model = "y"`, 1) +
			"\n[projects." + tomlBasicString(root) + "]\ntrust_level = \"trusted\"\n" +
			"\n[projects.\"/elsewhere\"]\ntrust_level = \"trusted\"\n"
	})
	if strings.Contains(after, "peer-") || strings.Count(after, "[projects.") != 1 || !strings.Contains(after, `[projects."/elsewhere"]`) {
		t.Fatalf("want only the unrelated /elsewhere table kept, got:\n%s", after)
	}
	if !strings.Contains(after, `model = "y"`) {
		t.Fatalf("concurrent edit lost:\n%s", after)
	}
}

func TestTrustGuard_PreservesMode(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, "config.toml")
	if err := os.WriteFile(cfg, []byte("a = 1\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfg, 0o640); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(cfg)
	if err != nil {
		t.Fatal(err)
	}
	wantMode := beforeInfo.Mode().Perm()
	root := t.TempDir()
	r := &trustWritingRunner{configPath: cfg, root: root}
	d := New(Config{Runner: r, WorkspaceWrite: true, BlobRoot: t.TempDir(), CodexHome: home, Stderr: &bytes.Buffer{}})
	if _, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "e1", Turn: 1, Workdir: &root}, "x"); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != wantMode {
		t.Fatalf("mode %v, want original mode %v", fi.Mode().Perm(), wantMode)
	}
}

func TestProjectHeaderPath(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{`[projects."/a/b"]`, "/a/b", true},
		{`[projects.'/a/b']`, "/a/b", true},
		{`[projects."/a/\"q\"/\\x"]`, `/a/"q"/\x`, true},
		{`[[projects."/a"]]`, "", false},
		{`[projects]`, "", false},
		{`[projects."/a".sub]`, "", false},
		{`[projects."/a\n"]`, "", false},
		{`[model_providers."/a"]`, "", false},
	}
	for _, c := range cases {
		got, ok := projectHeaderPath(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("projectHeaderPath(%q) = %q,%v; want %q,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestTrustGuard_EligibleIsAncestry(t *testing.T) {
	root, ancestor, volumeRoot := "/w/repo/sub", "/w/repo", "/"
	deeper, prefix, sibling, outside := "/w/repo/sub/deeper", "/w/rep", "/w/repo2", "/x"
	if runtime.GOOS == "windows" {
		root, ancestor, volumeRoot = `C:\w\repo\sub`, `C:\w\repo`, `C:\`
		deeper, prefix, sibling, outside = `C:\w\repo\sub\deeper`, `C:\w\rep`, `C:\w\repo2`, `D:\x`
	}
	g := &trustGuard{roots: []string{root}}
	for p, want := range map[string]bool{
		root: true, ancestor: true, volumeRoot: true,
		deeper: false, prefix: false, sibling: false, outside: false,
	} {
		if got := g.eligible(p); got != want {
			t.Errorf("eligible(%q)=%v want %v", p, got, want)
		}
	}
}

func TestRevertProjectTables_AncestorTrailingBlankNotReported(t *testing.T) {
	ancestor, root := "/w", "/w/repo"
	if runtime.GOOS == "windows" {
		ancestor, root = `C:\w`, `C:\w\repo`
	}
	before := "[projects." + tomlBasicString(ancestor) + "]\ntrust_level = \"trusted\"\n"
	after := before + "\n[projects." + tomlBasicString(root) + "]\ntrust_level = \"trusted\"\n"
	out, reverted := revertProjectTables(before, after, (&trustGuard{roots: []string{root}}).eligible)
	if out != before {
		t.Fatalf("got %q", out)
	}
	if len(reverted) != 1 || reverted[0] != root {
		t.Fatalf("reverted = %v", reverted)
	}
}

func TestCodexTrustGuard_LiveOffline_Production(t *testing.T) {
	if os.Getenv("PEER_TEST_CODEX_TRUST_OFFLINE") != "1" {
		t.Skip("set PEER_TEST_CODEX_TRUST_OFFLINE=1 (needs codex on PATH; spends no quota)")
	}
	control, controlWorkdir := runCodexTrustGuardLiveOffline(t, false, nil)
	controlWroteGrant := hasTrustGrantForWorkdir(control, controlWorkdir)
	if controlWroteGrant {
		t.Logf("unguarded codex wrote a trust grant on the production path for %q", controlWorkdir)
	} else {
		t.Logf("codex wrote no grant on the production path")
	}

	got, guardedWorkdir := runCodexTrustGuardLiveOffline(t, true, nil)
	if hasTrustGrantForWorkdir(got, guardedWorkdir) {
		t.Fatalf("guarded run left a trust grant behind:\n%s", got)
	}
	if controlWroteGrant {
		t.Log("the guarded run left no grant behind after the unguarded production-path positive control wrote one; this is a revert proof")
	}
}

func TestCodexTrustGuard_LiveOffline_TrustFlagControl(t *testing.T) {
	if os.Getenv("PEER_TEST_CODEX_TRUST_OFFLINE") != "1" {
		t.Skip("set PEER_TEST_CODEX_TRUST_OFFLINE=1 (needs codex on PATH; spends no quota)")
	}

	helpHome := t.TempDir()
	helpConfig := filepath.Join(helpHome, "config.toml")
	if err := os.WriteFile(helpConfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	help := exec.Command("codex", "exec", "--help")
	help.Env = liveOfflineCodexEnv(helpHome)
	helpOut, err := help.CombinedOutput()
	if err != nil {
		t.Fatalf("probe codex exec --help: %v\n%s", err, helpOut)
	}
	if !strings.Contains(string(helpOut), "--trust") {
		t.Skip("codex lacks --trust (pre-0.174); the production cell covers revert because this version auto-writes grants")
	}

	withTrust := func(r Runner) Runner { return trustFlagRunner{runner: r} }
	control, controlWorkdir := runCodexTrustGuardLiveOffline(t, false, withTrust)
	if !hasTrustGrantForWorkdir(control, controlWorkdir) {
		t.Fatalf("positive control failed: unguarded codex with --trust (and without --ignore-user-config, which 0.174.0 refuses alongside it; the guard reverts whatever argv wrote config.toml) did not write a trust grant naming %q; config was %q", controlWorkdir, control)
	}

	got, guardedWorkdir := runCodexTrustGuardLiveOffline(t, true, withTrust)
	if hasTrustGrantForWorkdir(got, guardedWorkdir) {
		t.Fatalf("guarded codex with --trust left a trust grant behind:\n%s", got)
	}
}

func runCodexTrustGuardLiveOffline(t *testing.T, guarded bool, wrap func(Runner) Runner) (config, workdir string) {
	t.Helper()
	home := t.TempDir()
	workdir = t.TempDir()
	if out, err := exec.Command("git", "init", "-q", workdir).CombinedOutput(); err != nil {
		t.Fatalf("git init %q: %v\n%s", workdir, err, out)
	}
	cfg := filepath.Join(home, "config.toml")
	if err := os.WriteFile(cfg, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	var runner Runner = ExecRunner{}
	if !guarded {
		bypassCapture = ""
		runner = bypassGuardRunner{}
	}
	if wrap != nil {
		runner = wrap(runner)
	}
	environ := func() []string { return liveOfflineCodexEnv(home) }
	var errBuf bytes.Buffer
	d := New(Config{Runner: runner, WorkspaceWrite: true, BlobRoot: t.TempDir(), CodexHome: home, Environ: environ, Stderr: &errBuf})
	_, _ = d.Invoke(context.Background(), &driver.Engagement{EngagementID: "e1", Turn: 1, Workdir: &workdir}, "say hi")
	if !guarded {
		return bypassCapture, workdir
	}
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatalf("read guarded config.toml: %v", err)
	}
	return string(b), workdir
}

func liveOfflineCodexEnv(home string) []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CODEX_HOME=" + home, "TMPDIR=" + os.TempDir()}
}

func hasTrustGrantForWorkdir(config, workdir string) bool {
	workdirs := map[string]bool{filepath.Clean(workdir): true}
	if realWorkdir, err := filepath.EvalSymlinks(workdir); err == nil {
		workdirs[filepath.Clean(realWorkdir)] = true
	}
	lines := splitKeepNL(config)
	for _, table := range parseProjectTables(lines) {
		if !workdirs[filepath.Clean(table.path)] {
			continue
		}
		for _, line := range lines[table.start+1 : table.end] {
			key, _, ok := strings.Cut(strings.TrimSpace(line), "=")
			if ok && strings.TrimSpace(key) == "trust_level" {
				return true
			}
		}
	}
	return false
}

var bypassCapture string

type bypassGuardRunner struct{}

func (bypassGuardRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, tap *provstream.Tap, pidCB func(int)) ([]byte, error) {
	out, err := ExecRunner{}.Run(ctx, name, args, dir, env, stderrW, tap, pidCB)
	for _, kv := range env {
		if h, ok := strings.CutPrefix(kv, "CODEX_HOME="); ok {
			b, _ := os.ReadFile(filepath.Join(h, "config.toml"))
			bypassCapture = string(b)
		}
	}
	return out, err
}

type trustFlagRunner struct {
	runner Runner
}

func (r trustFlagRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, tap *provstream.Tap, pidCB func(int)) ([]byte, error) {
	kept := make([]string, 0, len(args))
	for _, a := range args {
		if a != ignoreUserConfigFlag {
			kept = append(kept, a)
		}
	}
	withTrust := make([]string, 0, len(kept)+1)
	if len(kept) > 0 && kept[0] == "exec" {
		withTrust = append(withTrust, "exec", "--trust")
		withTrust = append(withTrust, kept[1:]...)
	} else {
		withTrust = append(withTrust, "--trust")
		withTrust = append(withTrust, kept...)
	}
	return r.runner.Run(ctx, name, withTrust, dir, env, stderrW, tap, pidCB)
}

func TestTrustGuard_LinkedWorktreeRevertsMainRoot(t *testing.T) {
	gitRun := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@e.test"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	main := t.TempDir()
	gitRun(main, "init", "-q")
	if err := os.WriteFile(filepath.Join(main, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(main, "add", ".")
	gitRun(main, "commit", "-qm", "init")
	wt := filepath.Join(t.TempDir(), "wt")
	gitRun(main, "worktree", "add", "-q", wt)

	home := t.TempDir()
	cfg := filepath.Join(home, "config.toml")
	before := "model = \"x\"\n"
	if err := os.WriteFile(cfg, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	realMain, _ := filepath.EvalSymlinks(main)
	r := &trustWritingRunner{configPath: cfg, root: realMain}
	d := New(Config{Runner: r, WorkspaceWrite: true, BlobRoot: t.TempDir(), CodexHome: home, Stderr: &bytes.Buffer{}})
	if _, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "e1", Turn: 1, Workdir: &wt}, "x"); err != nil {
		t.Fatal(err)
	}
	if !r.sawStanza {
		t.Fatal("positive control failed")
	}
	got, _ := os.ReadFile(cfg)
	if string(got) != before {
		t.Fatalf("main-root grant not reverted for a linked worktree:\n%s", got)
	}
}
