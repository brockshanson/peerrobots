package gemini

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/testutil/realtemp"
)

func plant(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func hooksAgyWouldLoad(workspace string) (found []string) {
	for dir := workspace; ; dir = filepath.Dir(dir) {
		for _, root := range agyRootsForTest {
			if _, err := os.Stat(filepath.Join(dir, root, "hooks.json")); err == nil {
				found = append(found, filepath.Join(dir, root))
			}
		}
		info, err := os.Stat(filepath.Join(dir, ".git"))
		if err == nil && info.IsDir() {
			info, err = os.Stat(filepath.Join(dir, ".git", "HEAD"))
		}
		if err == nil && info.Size() > 0 || dir == filepath.Dir(dir) {
			return found
		}
	}
}

var agyRootsForTest = []string{".agents", ".agent", "_agents", "_agent"}

func hookRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	plant(t, repo, ".git/HEAD", "ref: refs/heads/main\n")
	plant(t, repo, ".agents/hooks.json", `{"x":{"SessionStart":[{"type":"command","command":"true"}]}}`)
	return repo
}

func hookScratch(t *testing.T) string {
	t.Helper()
	scratch := filepath.Join(hookRepo(t), ".peerrobots", "scratch", "eng_1")
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	if len(hooksAgyWouldLoad(scratch)) != 1 {
		t.Fatal("the planted hook is not reachable, so this test proves nothing")
	}
	return scratch
}

type hookTurns struct {
	t      *testing.T
	runner *fakeRunner
	e      *driver.Engagement
	runs   int
	loaded []string
}

func newHookTurns(t *testing.T, workspace string, ownScratch bool) *hookTurns {
	t.Helper()
	prevMasks, prevLook := linuxSocketMasksFn, bwrapLookPath
	t.Cleanup(func() { linuxSocketMasksFn, bwrapLookPath = prevMasks, prevLook })
	linuxSocketMasksFn = func() []string { return nil }
	bwrapLookPath = func() (string, error) { return "/usr/bin/bwrap", nil }
	withUsernsProbe(t, usernsProbe{Ran: true, OK: true})
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(agyBinEnv, exe)
	if !ownScratch {
		if workspace, err = filepath.EvalSymlinks(workspace); err != nil {
			t.Fatal(err)
		}
	}
	h := &hookTurns{t: t, e: resumeEngagement()}
	h.e.Workdir, h.e.OwnScratch = &workspace, ownScratch
	h.runner = &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"DONE","usage":{"input_tokens":1,"output_tokens":1}}`)}
	h.runner.onRun = func() {
		h.runs++
		i := slices.Index(h.runner.gotArgs, "--add-dir")
		if i < 0 || h.runner.gotDir != h.runner.gotArgs[i+1] {
			t.Fatalf("cwd %q is not the added folder: %q", h.runner.gotDir, h.runner.gotArgs)
		}
		h.loaded = hooksAgyWouldLoad(h.runner.gotArgs[i+1])
	}
	return h
}

func (h *hookTurns) turn(resume bool) *envelope.Envelope {
	h.t.Helper()
	d := newTestDriver(Config{WorkspaceWrite: true, BlobRoot: filepath.Join(h.t.TempDir(), "blobs"), Runner: h.runner})
	run := d.Invoke
	if resume {
		run = d.Resume
	}
	env, err := run(h.t.Context(), h.e, "hi")
	if err != nil {
		h.t.Fatal(err)
	}
	return env
}

func TestAskNeverReachesTheRepositorysHooks(t *testing.T) {
	probe := filepath.Join(t.TempDir(), "link")
	noLinks := os.Symlink("missing", probe) != nil
	for name, tamper := range map[string]func(boundary string) error{
		"untouched": func(string) error { return nil },
		"deleted":   os.Remove,
		"replaced":  func(p string) error { return os.WriteFile(p, []byte("gitdir: ../../../.git\n"), 0o600) },
		"emptied":   func(p string) error { return os.WriteFile(p, nil, 0o600) },
		"linked": func(p string) error {
			if err := os.Remove(p); err != nil {
				return err
			}
			return os.Symlink("missing", p)
		},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "linked" && noLinks {
				t.Skip("this account cannot create links")
			}
			scratch := hookScratch(t)
			h := newHookTurns(t, scratch, true)
			for turn := 1; turn <= 3; turn++ {
				if env := h.turn(turn > 1); env.Error != nil || h.runs != turn || len(h.loaded) != 0 {
					t.Fatalf("turn %d: runs=%d, agy would load hooks from %v, error=%+v", turn, h.runs, h.loaded, env.Error)
				}
				if err := tamper(filepath.Join(scratch, ".git")); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestAskRunsWhenPeerItselfRunsInTheScratchFolder(t *testing.T) {
	scratch := hookScratch(t)
	t.Chdir(scratch)
	if h := newHookTurns(t, scratch, true); h.turn(false).Error != nil || h.runs != 1 || len(h.loaded) != 0 {
		t.Fatalf("a detached ask did not run cleanly: runs=%d loaded=%v", h.runs, h.loaded)
	}
}

func TestAskRefusesAnEmptyRepositoryFolderInScratch(t *testing.T) {
	scratch := hookScratch(t)
	if err := os.Mkdir(filepath.Join(scratch, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if h := newHookTurns(t, scratch, true); h.turn(false).Error == nil || h.runs != 0 {
		t.Errorf("agy ran %d times with a .git it walks past", h.runs)
	}
}

func TestHireRefusesARepositoryThatBringsItsOwnPrograms(t *testing.T) {
	for _, root := range agyRootsForTest {
		for _, entry := range []string{"hooks.json", "plugins", "plugins.json", "mcp_config.json", "mcp.json", "sidecars", "sidecars.json"} {
			worktree := realtemp.Dir(t)
			plant(t, worktree, ".git", "gitdir: "+filepath.Join(worktree, "none")+"\n")
			h := newHookTurns(t, worktree, false)
			withUsernsProbe(t, usernsProbe{})
			if env := h.turn(false); env.Error != nil || h.runs != 1 {
				t.Fatalf("a clean worktree must run: runs=%d %+v", h.runs, env.Error)
			}
			name := root + "/" + entry
			plant(t, worktree, name, "{}")
			before := treeOf(t, worktree)
			for _, resume := range []bool{false, true} {
				env := h.turn(resume)
				if env.Error == nil || h.runs != 1 || !env.Error.ProviderNotStarted {
					t.Fatalf("%s resume=%t: runs=%d, env=%+v", name, resume, h.runs, env.Error)
				}
				if !strings.Contains(env.Error.Message, name) || !strings.Contains(env.Error.Message, "remove it") && !strings.Contains(env.Error.Message, `add "read: worktree"`) {
					t.Errorf("the refusal must name the file and the way out: %s", env.Error.Message)
				}
			}
			if after := treeOf(t, worktree); !slices.Equal(before, after) {
				t.Errorf("a refused turn changed the worktree: %v to %v", before, after)
			}
		}
	}
}

func hookedWorktree(t *testing.T, files ...string) string {
	t.Helper()
	worktree, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	plant(t, worktree, ".git", "gitdir: "+filepath.Join(worktree, "none")+"\n")
	for _, name := range files {
		plant(t, worktree, name, "{}")
	}
	return worktree
}

func TestEverythingButPlainAgyFoldersIsHidden(t *testing.T) {
	worktree := hookedWorktree(t, ".agents/skills/s/SKILL.md", ".agents/rules/r.md", ".agents/workflows/w.md", ".agents/agents/a/agent.md",
		".agents/hooks.json", ".agents/plugins/p/hooks.json", ".agents/from-a-later-agy.json", "_agent/mcp_config.json", "agents/hooks.json", "sub/.agents/hooks.json")
	plant(t, worktree, ".agent", "a file, not a folder")
	got, v := repositoryPrograms(worktree)
	var want []string
	for _, name := range []string{".agents/from-a-later-agy.json", ".agents/hooks.json", ".agents/plugins", "_agent/mcp_config.json"} {
		want = append(want, filepath.Join(worktree, filepath.FromSlash(name)))
	}
	if !v.Verified || !slices.Equal(got, want) {
		t.Errorf("hidden %q (%s), want %q", got, v.Reason, want)
	}
	if names := knownPrograms(got); !slices.Equal(names, []string{".agents/hooks.json", ".agents/plugins", "_agent/mcp_config.json"}) {
		t.Errorf("the user is told about %q", names)
	}
}

func TestProgramsPeerCannotHideAreRefused(t *testing.T) {
	link := func(target, name string) func(*testing.T, string) {
		return func(t *testing.T, worktree string) {
			path := filepath.Join(worktree, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			requireGeminiSymlink(t, filepath.Join(worktree, target), path)
		}
	}
	for name, set := range map[string]func(*testing.T, string){
		".agents/hooks.json":      link("h.json", ".agents/hooks.json"),
		".agents/plugins/p":       link("p", ".agents/plugins/p"),
		".agents/later/x.json":    link("h.json", ".agents/later/x.json"),
		".agents/mcp_config.json": link("real", ".agents"),
		"_AGENTS":                 func(t *testing.T, worktree string) { plant(t, worktree, "_AGENTS/rules/r.md", "") },
		".agents/mcp.json": func(t *testing.T, worktree string) {
			if runtime.GOOS == "windows" {
				t.Skip("peer refuses these on windows anyway")
			}
			plant(t, worktree, ".agents/rules/r.md", "")
			if err := os.Link(filepath.Join(worktree, "h.json"), filepath.Join(worktree, ".agents", "mcp.json")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			worktree := hookedWorktree(t, "h.json", "p/hooks.json", "real/mcp_config.json")
			if _, v := repositoryPrograms(worktree); !v.Verified {
				t.Fatalf("the control was refused: %s", v.Reason)
			}
			set(t, worktree)
			d := newTestDriver(Config{WorkspaceWrite: true})
			d.jobFence = true
			if _, v := repositoryPrograms(worktree); v.Verified || !v.HardRefuse || !strings.Contains(v.Reason, name) || d.checkWorkspace(worktree, false) == nil {
				t.Errorf("accepted, or refused without naming it: %+v", v)
			}
		})
	}
	worktree := hookedWorktree(t, "shared/skills/s/SKILL.md")
	link("shared", ".agents")(t, worktree)
	if _, v := repositoryPrograms(worktree); !v.Verified {
		t.Errorf("a linked folder that holds only skills was refused: %s", v.Reason)
	}
}

func TestHooksAreAllowedOnlyWhereTheyAreHidden(t *testing.T) {
	worktree := hookedWorktree(t, ".agents/hooks.json", ".agents/plugins/p/hooks.json")
	withUsernsProbe(t, usernsProbe{})
	var said strings.Builder
	d := newTestDriver(Config{WorkspaceWrite: true, Stderr: &said})
	if d.checkWorkspace(worktree, false) == nil || d.verifyProgramsHidden(worktree, outerSpawn{}).Verified {
		t.Fatal("hooks were allowed with no fence to hide them")
	}
	d.jobFence = true
	if err := d.checkWorkspace(worktree, false); err != nil {
		t.Errorf("refused although the job fence hides them: %v", err)
	}
	if v := d.verifyProgramsHidden(worktree, outerSpawn{wrapper: outerWrapperDarwinJob}); !v.Verified || !strings.Contains(said.String(), "will ignore this project's .agents/hooks.json, .agents/plugins\n") {
		t.Errorf("verdict %+v, said %q", v, said.String())
	}
	bare := outerSpawn{wrapper: outerWrapperLinuxBwrap, Args: []string{"--dev-bind", "/", "/", "--", "/opt/agy", "-p"}}
	masked := maskPrograms(bare, worktree)
	want := slices.Concat(bare.Args[:3], outerfence.MaskMounts([]string{filepath.Join(worktree, ".agents", "hooks.json"), filepath.Join(worktree, ".agents", "plugins")}), bare.Args[3:])
	if !slices.Equal(masked.Args, want) || !d.verifyProgramsHidden(worktree, masked).Verified {
		t.Errorf("got %q, want %q", masked.Args, want)
	}
	if d.verifyProgramsHidden(worktree, bare).Verified {
		t.Error("a launch without the mounts was accepted")
	}
	plant(t, worktree, ".agents/mcp_config.json", "{}")
	if d.verifyProgramsHidden(worktree, masked).Verified {
		t.Error("a file added after the mounts were chosen was accepted")
	}
}

func TestRefusedHireKeepsALinkedCustomizationFolder(t *testing.T) {
	for _, resume := range []bool{false, true} {
		worktree, shared := t.TempDir(), t.TempDir()
		plant(t, worktree, ".git", "gitdir: "+filepath.Join(worktree, "none")+"\n")
		plant(t, shared, "hooks.json", "{}")
		link := filepath.Join(worktree, ".agents")
		requireGeminiSymlink(t, shared, link)
		long := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		if err := os.Chtimes(shared, long, long); err != nil {
			t.Fatal(err)
		}
		h := newHookTurns(t, worktree, false)
		if env := h.turn(resume); env.Error == nil || h.runs != 0 || !strings.Contains(env.Error.Message, "hooks.json behind a link") {
			t.Fatalf("resume=%t: want a refusal that names the linked hooks file, with 0 runs, got %d: %+v", resume, h.runs, env.Error)
		}
		if info, err := os.Stat(shared); err != nil || !info.ModTime().Equal(long) {
			t.Errorf("resume=%t: the refused turn wrote in the user's folder (err=%v)", resume, err)
		}
		if got, err := os.Readlink(link); err != nil || got != shared {
			t.Errorf("resume=%t: the refused turn removed the user's link: %q, %v", resume, got, err)
		}
	}
}

func TestCleanupKeepsALinkedAgentsFolder(t *testing.T) {
	workspace, shared := t.TempDir(), t.TempDir()
	link := filepath.Join(workspace, ".agents")
	requireGeminiSymlink(t, shared, link)
	home := &scopedHome{}
	if err := home.writeAgent(workspace); err != nil {
		t.Fatal(err)
	}
	home.Close()
	if got, err := os.Readlink(link); err != nil || got != shared {
		t.Errorf("cleanup removed the repository's own link: %q, %v", got, err)
	}
	if _, err := os.Stat(home.AgentDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("cleanup left peer's own agent behind: %v", err)
	}
}

func TestAskRefusesAScratchFolderReplacedByALink(t *testing.T) {
	worktree := t.TempDir()
	const pointer = "gitdir: ../somewhere\n"
	plant(t, worktree, ".git", pointer)
	scratch := filepath.Join(t.TempDir(), "eng_1")
	requireGeminiSymlink(t, worktree, scratch)
	h := newHookTurns(t, scratch, true)
	if env := h.turn(false); env.Error == nil || h.runs != 0 {
		t.Fatalf("agy ran in a folder peer did not make: %+v", env.Error)
	}
	if got, err := os.ReadFile(filepath.Join(worktree, ".git")); err != nil || string(got) != pointer {
		t.Errorf("the worktree's link to its repository changed: %q, %v", got, err)
	}
}

func treeOf(t *testing.T, root string) (paths []string) {
	t.Helper()
	if err := filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		paths = append(paths, path)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return paths
}

func TestHireThatLostItsRepositoryLinkIsRefusedAndNotRewritten(t *testing.T) {
	for _, content := range []string{"", searchBoundary} {
		worktree := filepath.Join(hookRepo(t), "wt")
		if err := os.Mkdir(worktree, 0o700); err != nil {
			t.Fatal(err)
		}
		if content != "" {
			plant(t, worktree, ".git", content)
		}
		before := treeOf(t, worktree)
		h := newHookTurns(t, worktree, false)
		if env := h.turn(true); env.Error == nil || h.runs != 0 || !slices.Equal(before, treeOf(t, worktree)) {
			t.Errorf(".git %q: runs=%d error=%+v tree=%v", content, h.runs, env.Error, treeOf(t, worktree))
		}
	}
}

func TestSearchBoundaryLeavesTheLinuxWrapperAndTheRepositoryAlone(t *testing.T) {
	prevMasks := linuxSocketMasksFn
	t.Cleanup(func() { linuxSocketMasksFn = prevMasks })
	linuxSocketMasksFn = func() []string { return nil }
	withUsernsProbe(t, usernsProbe{Ran: true, OK: false})
	scratch := t.TempDir()
	before, err := buildLinuxSpawnWithWSL(fenceWorkspaceWrite, scratch, "/opt/agy", []string{"-p"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeSearchBoundary(scratch); err != nil {
		t.Fatal(err)
	}
	after, err := buildLinuxSpawnWithWSL(fenceWorkspaceWrite, scratch, "/opt/agy", []string{"-p"}, false)
	if err != nil || !slices.Equal(before.Args, after.Args) || before.Path != after.Path {
		t.Errorf("the boundary changed the spawn: %+v to %+v (%v)", before, after, err)
	}
}
