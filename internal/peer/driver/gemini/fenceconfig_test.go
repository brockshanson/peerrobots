package gemini

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

func requireGeminiSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("creating a symlink requires Windows Developer Mode or SeCreateSymbolicLinkPrivilege: %v", err)
		}
		t.Fatal(err)
	}
}

func TestInvokeDropsSkipPermissionsFlag(t *testing.T) {
	for _, tc := range []struct {
		name           string
		workspaceWrite bool
	}{
		{"ask", false},
		{"hire", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fr := &fakeRunner{stdout: []byte(`{"status":"SUCCESS","response":"ok","conversation_id":"c1","num_turns":1}`)}
			d := newTestDriver(Config{
				Runner:         fr,
				BlobRoot:       t.TempDir(),
				Stderr:         &strings.Builder{},
				AddDir:         t.TempDir(),
				WorkspaceWrite: tc.workspaceWrite,
				RealHome:       t.TempDir(),
				Environ:        func() []string { return []string{"PATH=/usr/bin", "HOME=/original/home"} },
			})
			wd := t.TempDir()
			e := &driver.Engagement{EngagementID: "e1", Workdir: &wd, OwnScratch: true}
			if _, err := d.Invoke(context.Background(), e, "hello"); err != nil {
				t.Fatalf("Invoke: %v", err)
			}
			if slices.Contains(fr.gotArgs, "--dangerously-skip-permissions") {
				t.Fatalf("--dangerously-skip-permissions is back in the invocation; it auto-approves the sandbox-bypass prompt and voids the fence.\nargs: %v", fr.gotArgs)
			}
			if !slices.Contains(fr.gotArgs, "--sandbox") {
				t.Fatalf("--sandbox missing from the invocation; it is the argv flag that holds the shell/net/services fence.\nargs: %v", fr.gotArgs)
			}
		})
	}
}

func TestInvokeScopesHome(t *testing.T) {
	fr := &fakeRunner{stdout: []byte(`{"status":"SUCCESS","response":"ok","conversation_id":"c1","num_turns":1}`)}
	d := newTestDriver(Config{
		Runner:   fr,
		BlobRoot: t.TempDir(),
		Stderr:   &strings.Builder{},
		AddDir:   t.TempDir(),
		RealHome: t.TempDir(),
		Environ:  func() []string { return []string{"PATH=/usr/bin", "HOME=/original/home"} },
	})
	wd := t.TempDir()
	if _, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "e1", Workdir: &wd, OwnScratch: true}, "hi"); err != nil {
		t.Fatalf("Invoke: %v", err)
	}

	var homes []string
	for _, kv := range fr.gotEnv {
		if strings.HasPrefix(kv, "HOME=") {
			homes = append(homes, kv)
		}
	}
	if len(homes) != 1 {
		t.Fatalf("want exactly one HOME in the subprocess env, got %v (env: %v)", homes, fr.gotEnv)
	}
	if homes[0] == "HOME=/original/home" {
		t.Fatalf("subprocess inherited the caller's HOME; it would read the user's global agy settings")
	}
	if !slices.Contains(fr.gotEnv, "PATH=/usr/bin") {
		t.Fatalf("scoped env dropped the rest of the environment: %v", fr.gotEnv)
	}
}

func TestInvokeAndResume_RefuseFinalSpawnEnvError(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(*Driver, *driver.Engagement) error
		e    *driver.Engagement
	}{
		{"invoke", func(d *Driver, e *driver.Engagement) error {
			_, err := d.Invoke(context.Background(), e, "offline")
			return err
		}, func() *driver.Engagement {
			wd := t.TempDir()
			return &driver.Engagement{EngagementID: "final-invoke", Turn: 1, Workdir: &wd, OwnScratch: true}
		}()},
		{"resume", func(d *Driver, e *driver.Engagement) error {
			_, err := d.Resume(context.Background(), e, "offline")
			return err
		}, func() *driver.Engagement {
			id := "conversation-final"
			wd := t.TempDir()
			return &driver.Engagement{EngagementID: "final-resume", Turn: 2, Workdir: &wd, OwnScratch: true, Continuation: &driver.EngagementContinuation{Kind: "conversation", ID: &id}}
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fr := &fakeRunner{}
			d := newTestDriver(Config{Runner: fr, BlobRoot: t.TempDir(), Stderr: &strings.Builder{}, AddDir: t.TempDir(), RealHome: t.TempDir(), Environ: func() []string { return []string{"PATH=/usr/bin", "HOME=/original/home"} }})
			d.spawnEnvFinalizer = func(_ driver.SeatID, env []string) ([]string, error) {
				return env, &driver.SecretEnvError{Seat: d.Seat(), Names: []string{"GEMINI_API_KEY"}}
			}
			var denied *driver.SecretEnvError
			if err := tc.call(d, tc.e); !errors.As(err, &denied) {
				t.Fatalf("error = %v, want SecretEnvError", err)
			}
			if fr.gotArgs != nil {
				t.Fatal("runner was called after the final environment guard refused")
			}
		})
	}
}

func TestNew_RefusesCredentialAfterSeatEnvironmentBuilder(t *testing.T) {
	originalNames, originalSet := secretsAllowlist, secretsAllowlistSet
	secretsAllowlist = append(append([]string(nil), secretsAllowlist...), "GEMINI_API_KEY")
	secretsAllowlistSet = envallow.NewSet(secretsAllowlist...)
	t.Cleanup(func() { secretsAllowlist, secretsAllowlistSet = originalNames, originalSet })

	fr := &fakeRunner{}
	d := newTestDriver(Config{
		Runner:   fr,
		BlobRoot: t.TempDir(),
		Stderr:   &strings.Builder{},
		AddDir:   t.TempDir(),
		RealHome: t.TempDir(),
		Environ: func() []string {
			return []string{"PATH=/usr/bin", "HOME=/original/home", "GEMINI_API_KEY=must-not-spawn"}
		},
	})
	wd := t.TempDir()
	_, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "final-real", Turn: 1, Workdir: &wd, OwnScratch: true}, "offline")
	var denied *driver.SecretEnvError
	if !errors.As(err, &denied) {
		t.Fatalf("Invoke error = %v, want SecretEnvError", err)
	}
	if fr.gotArgs != nil {
		t.Fatal("runner was called after New's real final environment guard refused")
	}
}

func TestSettingsForPostures(t *testing.T) {
	ask := settingsFor(fenceReadOnly, "")
	if ask.AllowNonWorkspaceAccess {
		t.Fatalf("ask posture must set allowNonWorkspaceAccess false")
	}
	if ask.ToolPermission != "request-review" {
		t.Fatalf("ask posture toolPermission = %q, want request-review (measured: every shell command hard-denies)", ask.ToolPermission)
	}
	hire := settingsFor(fenceWorkspaceWrite, "")
	if hire.ToolPermission != "proceed-in-sandbox" {
		t.Fatalf("hire posture toolPermission = %q, want proceed-in-sandbox", hire.ToolPermission)
	}
	if hire.AllowNonWorkspaceAccess {
		t.Fatalf("hire posture must ALSO set allowNonWorkspaceAccess false — it is the only thing bounding the write_to_file tool")
	}
	for _, s := range []agySettings{ask, hire} {
		if len(s.Permissions.Allow) != 0 {
			t.Fatalf("permissions.allow must be empty so the user's global command(bd) grant cannot reach a fenced engagement, got %v", s.Permissions.Allow)
		}
	}
	blob, err := json.Marshal(ask)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(blob), `"allow":[]`) {
		t.Fatalf("empty allowlist did not marshal as []: %s", blob)
	}
}

func TestNewScopedHomeStagesDarwinAuthFilesByAgyVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercises macOS link-only credential staging; native Windows has no measured credential layout")
	}
	withTmpdirPlatform(t, "darwin")
	legacy := []string{
		oauthTokenRelPath,
		".gemini/antigravity-unified-session",
		filepath.Join("Library", "Application Support", "Antigravity", "credential-user-scope"),
	}
	current := []string{
		".gemini/antigravity-unified-session",
	}
	obsolete := []string{".gemini/oauth_creds.json"}

	for _, tc := range []struct {
		name, version string
		stage         []string
		omit          []string
	}{
		{"1.5.30", "1.5.30", legacy, obsolete},
		{"1.5.32", "1.5.32", current, append([]string{oauthTokenRelPath, filepath.Join("Library", "Application Support", "Antigravity", "credential-user-scope")}, obsolete...)},
		{"1.5.33", "1.5.33", nil, append(append(append([]string(nil), legacy...), current...), obsolete...)},
		{"version absent", "", nil, append(append(append([]string(nil), legacy...), current...), obsolete...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			realHome := t.TempDir()
			for _, rel := range append(append([]string(nil), tc.stage...), tc.omit...) {
				path := filepath.Join(realHome, rel)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(rel), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			sh, err := newScopedHomeForVersion(fenceWorkspaceWrite, realHome, t.TempDir(), tc.version)
			if err != nil {
				t.Fatalf("newScopedHomeForVersion: %v", err)
			}
			root := sh.Root

			for _, rel := range tc.stage {
				got, err := os.ReadFile(filepath.Join(root, rel))
				if err != nil {
					t.Fatalf("auth file %q not readable through the scoped HOME: %v", rel, err)
				}
				if string(got) != rel {
					t.Fatalf("auth file %q content = %q", rel, got)
				}
				if runtime.GOOS != "windows" {
					link, err := os.Readlink(filepath.Join(root, rel))
					if err != nil || link != filepath.Join(realHome, rel) {
						t.Fatalf("scoped auth file %q link = %q, %v; want %q", rel, link, err, filepath.Join(realHome, rel))
					}
				}
			}
			for _, rel := range tc.omit {
				if _, err := os.Lstat(filepath.Join(root, rel)); !os.IsNotExist(err) {
					t.Fatalf("agy %s staged another version's auth file %q: %v", tc.version, rel, err)
				}
			}

			sh.Close()
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatalf("Close did not remove the scoped HOME (%v) — the artifact dir is the ONLY place the seat's write_to_file calls can land, so it must not outlive the engagement", err)
			}
		})
	}
}

func TestNewScopedHome1532RefusesCopyFallbackForMarkerFile(t *testing.T) {
	withTmpdirPlatform(t, "darwin")
	realHome := t.TempDir()
	for _, rel := range []string{".gemini/antigravity-unified-session"} {
		path := filepath.Join(realHome, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(rel), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	original := symlinkFile
	symlinkFile = func(string, string) error { return errors.New("fixture symlink denial") }
	t.Cleanup(func() { symlinkFile = original })

	if _, err := newScopedHomeForVersion(fenceReadOnly, realHome, t.TempDir(), "1.5.32"); err == nil || !strings.Contains(err.Error(), "fixture symlink denial") {
		t.Fatalf("1.5.32 marker staging error = %v, want link-only failure rather than a copy", err)
	}
}

func TestPrepareFenceStages1532AuthLayout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercises macOS link-only 1.5.32 credential staging; native Windows has no measured credential layout")
	}
	withTmpdirPlatform(t, "darwin")
	realHome := t.TempDir()
	for _, rel := range []string{
		".gemini/antigravity-unified-session",
		".gemini/oauth_creds.json",
		oauthTokenRelPath,
	} {
		path := filepath.Join(realHome, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(rel), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d := newTestDriver(Config{
		RealHome:     realHome,
		AddDir:       t.TempDir(),
		VersionProbe: func() string { return "agy 1.5.32" },
	})
	sh, err := d.prepareFence(t.TempDir())
	if err != nil {
		t.Fatalf("prepareFence: %v", err)
	}
	defer sh.Close()

	for _, rel := range []string{".gemini/antigravity-unified-session"} {
		link, err := os.Readlink(filepath.Join(sh.Root, rel))
		if err != nil || link != filepath.Join(realHome, rel) {
			t.Fatalf("prepareFence 1.5.32 marker link %q = %q, %v; want %q", rel, link, err, filepath.Join(realHome, rel))
		}
	}
	if _, err := os.Lstat(filepath.Join(sh.Root, ".gemini", "oauth_creds.json")); !os.IsNotExist(err) {
		t.Fatalf("prepareFence staged obsolete 1.5.32 oauth_creds.json: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(sh.Root, oauthTokenRelPath)); !os.IsNotExist(err) {
		t.Fatalf("prepareFence staged 1.5.30 token for agy 1.5.32: %v", err)
	}
}

func TestPrepareFenceStages1530AuthLayout(t *testing.T) {
	withTmpdirPlatform(t, "darwin")
	realHome := t.TempDir()
	legacyOnly := []string{
		oauthTokenRelPath,
		filepath.Join("Library", "Application Support", "Antigravity", "credential-user-scope"),
	}
	for _, rel := range legacyOnly {
		path := filepath.Join(realHome, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(rel), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d := newTestDriver(Config{
		RealHome:     realHome,
		AddDir:       t.TempDir(),
		VersionProbe: func() string { return "agy 1.5.30" },
	})
	sh, err := d.prepareFence(t.TempDir())
	if err != nil {
		t.Fatalf("prepareFence: %v", err)
	}
	defer sh.Close()

	for _, rel := range legacyOnly {
		got, err := os.ReadFile(filepath.Join(sh.Root, rel))
		if err != nil || string(got) != rel {
			t.Fatalf("prepareFence did not stage agy 1.5.30 auth file %q: %q, %v", rel, got, err)
		}
	}
}

func TestNewScopedHomeStagesOnlyLinuxAuthFile(t *testing.T) {
	withTmpdirPlatform(t, "linux")
	realHome := t.TempDir()
	paths := []string{
		oauthTokenRelPath,
		".gemini/antigravity-unified-session",
		filepath.Join("Library", "Application Support", "Antigravity", "credential-user-scope"),
	}
	for _, rel := range paths {
		path := filepath.Join(realHome, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(rel), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	sh, err := newScopedHome(fenceReadOnly, realHome, t.TempDir())
	if err != nil {
		t.Fatalf("newScopedHome: %v", err)
	}
	defer sh.Close()

	if got, err := os.ReadFile(filepath.Join(sh.Root, oauthTokenRelPath)); err != nil || string(got) != oauthTokenRelPath {
		t.Fatalf("linux oauth token = %q, %v; want staged token", got, err)
	}
	for _, rel := range paths[1:] {
		if _, err := os.Lstat(filepath.Join(sh.Root, rel)); !os.IsNotExist(err) {
			t.Fatalf("linux staged darwin-only auth file %q: %v", rel, err)
		}
	}
}

func TestNewScopedHomeStagesNoWindowsAuthFiles(t *testing.T) {
	withTmpdirPlatform(t, "windows")
	realHome := t.TempDir()
	paths := []string{
		oauthTokenRelPath,
		".gemini/antigravity-unified-session",
		filepath.Join("Library", "Application Support", "Antigravity", "credential-user-scope"),
	}
	for _, rel := range paths {
		path := filepath.Join(realHome, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(rel), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	sh, err := newScopedHome(fenceReadOnly, realHome, t.TempDir())
	if err != nil {
		t.Fatalf("newScopedHome: %v", err)
	}
	defer sh.Close()

	for _, rel := range paths {
		if _, err := os.Lstat(filepath.Join(sh.Root, rel)); !os.IsNotExist(err) {
			t.Fatalf("windows staged unmeasured auth file %q: %v", rel, err)
		}
	}
}

func TestNewScopedHomeRejectsNonRegularAuthPath(t *testing.T) {
	withTmpdirPlatform(t, "darwin")
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TEMP", tmp)
	t.Setenv("TMP", tmp)

	for _, tc := range []struct {
		name, version, path string
	}{
		{"legacy token", "1.5.30", oauthTokenRelPath},
		{"1.5.32 marker", "1.5.32", ".gemini/antigravity-unified-session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			realHome := t.TempDir()
			path := filepath.Join(realHome, filepath.FromSlash(tc.path))
			if err := os.MkdirAll(path, 0o700); err != nil {
				t.Fatal(err)
			}

			sh, err := newScopedHomeForVersion(fenceReadOnly, realHome, t.TempDir(), tc.version)
			if sh != nil {
				t.Cleanup(sh.Close)
			}
			if err == nil || !strings.Contains(err.Error(), "not a regular file") {
				t.Fatalf("agy %s directory auth path error = %v, want non-regular-file rejection", tc.version, err)
			}
			left, err := filepath.Glob(filepath.Join(tmp, scopedHomePrefix+"*"))
			if err != nil {
				t.Fatal(err)
			}
			if len(left) != 0 {
				t.Fatalf("agy %s failed auth staging left scoped homes behind: %v", tc.version, left)
			}
		})
	}
}

func TestVerifyFenceHardGates(t *testing.T) {
	newHome := func(t *testing.T, mode fenceMode) (*scopedHome, string) {
		t.Helper()
		ws := t.TempDir()
		sh, err := newScopedHome(mode, t.TempDir(), ws)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(sh.Close)
		return sh, ws
	}
	agentFlag := func(sh *scopedHome) string {
		if sh == nil {
			return "none"
		}
		return sh.AgentID
	}
	askArgs := func(sh *scopedHome) []string {
		return []string{"-p", "x", "--agent", agentFlag(sh), "--sandbox"}
	}
	hireArgs := func(sh *scopedHome, addDir string) []string {
		return []string{"-p", "x", "--add-dir", addDir, "--agent", agentFlag(sh), "--sandbox", "--mode", "accept-edits"}
	}

	t.Run("ask happy path verifies", func(t *testing.T) {
		sh, ws := newHome(t, fenceReadOnly)
		if v := verifyFence(askArgs(sh), fenceReadOnly, sh, ws); !v.Verified {
			t.Fatalf("want verified, got %q", v.Reason)
		}
	})

	t.Run("hire happy path verifies", func(t *testing.T) {
		sh, ws := newHome(t, fenceWorkspaceWrite)
		if v := verifyFence(hireArgs(sh, ws), fenceWorkspaceWrite, sh, ws); !v.Verified {
			t.Fatalf("want verified, got %q", v.Reason)
		}
	})

	t.Run("skip flag fails even with sandbox present", func(t *testing.T) {
		sh, ws := newHome(t, fenceReadOnly)
		args := []string{"-p", "x", "--sandbox", "--dangerously-skip-permissions"}
		if v := verifyFence(args, fenceReadOnly, sh, ws); v.Verified {
			t.Fatalf("verify passed with both --sandbox and --dangerously-skip-permissions; that combination confines NOTHING (issue #36)")
		}
	})

	t.Run("missing sandbox fails", func(t *testing.T) {
		sh, ws := newHome(t, fenceReadOnly)
		if v := verifyFence([]string{"-p", "x"}, fenceReadOnly, sh, ws); v.Verified {
			t.Fatalf("verify passed without --sandbox")
		}
	})

	t.Run("hire without accept-edits fails", func(t *testing.T) {
		sh, ws := newHome(t, fenceWorkspaceWrite)
		args := []string{"-p", "x", "--add-dir", ws, "--sandbox"}
		if v := verifyFence(args, fenceWorkspaceWrite, sh, ws); v.Verified {
			t.Fatalf("verify passed for a workspace-write engagement with no --mode accept-edits")
		}
	})

	t.Run("hire with a foreign add-dir fails", func(t *testing.T) {
		sh, _ := newHome(t, fenceWorkspaceWrite)
		other := t.TempDir()
		if v := verifyFence(hireArgs(sh, other), fenceWorkspaceWrite, sh, other); v.Verified {
			t.Fatalf("verify passed with --add-dir naming a directory the project does not grant")
		}
	})

	t.Run("read-only posture with a project fails", func(t *testing.T) {
		sh, ws := newHome(t, fenceReadOnly)
		sh.Workspace = ws
		if err := sh.writeProject(); err != nil {
			t.Fatal(err)
		}
		if v := verifyFence(askArgs(sh), fenceReadOnly, sh, ws); v.Verified {
			t.Fatalf("verify passed for a read-only engagement carrying an agy project")
		}
	})

	t.Run("hire without a project fails", func(t *testing.T) {
		sh, ws := newHome(t, fenceWorkspaceWrite)
		if err := os.RemoveAll(filepath.Join(sh.Root, projectsRelDir)); err != nil {
			t.Fatal(err)
		}
		if v := verifyFence(hireArgs(sh, ws), fenceWorkspaceWrite, sh, ws); v.Verified {
			t.Fatalf("verify passed for a workspace-write engagement with no project; the write tool would be artifact-confined and the seat could not work")
		}
	})

	t.Run("project carrying permission grants fails", func(t *testing.T) {
		sh, ws := newHome(t, fenceWorkspaceWrite)
		proj, err := readSoleProject(sh.Root)
		if err != nil {
			t.Fatal(err)
		}
		proj.PermissionGrants.Inner.Allow = []string{"unsandboxed(bd)"}
		blob, err := json.MarshalIndent(proj, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sh.Root, projectsRelDir, proj.ID+".json"), blob, 0o600); err != nil {
			t.Fatal(err)
		}
		if v := verifyFence(hireArgs(sh, ws), fenceWorkspaceWrite, sh, ws); v.Verified {
			t.Fatalf("verify passed for a project granting unsandboxed(bd)")
		}
	})

	t.Run("no scoped home fails", func(t *testing.T) {
		if v := verifyFence(askArgs(nil), fenceReadOnly, nil, ""); v.Verified {
			t.Fatalf("verify passed with no driver-authored HOME; the run would inherit the user's global allowlist")
		}
	})

	t.Run("posture mismatch fails", func(t *testing.T) {
		sh, ws := newHome(t, fenceReadOnly)
		if v := verifyFence(hireArgs(sh, ws), fenceWorkspaceWrite, sh, ws); v.Verified {
			t.Fatalf("verify passed with a HOME written for a different posture than the invocation")
		}
	})

	t.Run("clobbered settings fail", func(t *testing.T) {
		sh, ws := newHome(t, fenceReadOnly)
		clobbered := `{"allowNonWorkspaceAccess":true,"toolPermission":"request-review","permissions":{"allow":[]}}`
		if err := os.WriteFile(filepath.Join(sh.Root, settingsRelPath), []byte(clobbered), 0o600); err != nil {
			t.Fatal(err)
		}
		if v := verifyFence(askArgs(sh), fenceReadOnly, sh, ws); v.Verified {
			t.Fatalf("verify passed against a settings file whose allowNonWorkspaceAccess had been flipped to true")
		}
	})

	t.Run("reintroduced allowlist fails", func(t *testing.T) {
		sh, ws := newHome(t, fenceReadOnly)
		clobbered := `{"allowNonWorkspaceAccess":false,"toolPermission":"request-review","permissions":{"allow":["command(bd)"]}}`
		if err := os.WriteFile(filepath.Join(sh.Root, settingsRelPath), []byte(clobbered), 0o600); err != nil {
			t.Fatal(err)
		}
		if v := verifyFence(askArgs(sh), fenceReadOnly, sh, ws); v.Verified {
			t.Fatalf("verify passed with command(bd) allowlisted — that is precisely the ledger exposure sample0112 tracks")
		}
	})

	t.Run("unreadable settings fail", func(t *testing.T) {
		sh, ws := newHome(t, fenceReadOnly)
		if err := os.Remove(filepath.Join(sh.Root, settingsRelPath)); err != nil {
			t.Fatal(err)
		}
		if v := verifyFence(askArgs(sh), fenceReadOnly, sh, ws); v.Verified {
			t.Fatalf("verify passed with no settings file at all")
		}
	})
}

func TestScopedHomeMarkerLifecycle(t *testing.T) {
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	sh, err := newScopedHome(fenceWorkspaceWrite, t.TempDir(), ws)
	if err != nil {
		t.Fatalf("newScopedHome: %v", err)
	}

	markerDir := filepath.Join(ws, markerRelDir)
	entries, err := os.ReadDir(markerDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("want exactly one marker file in %s, got %v (err %v)", markerDir, entries, err)
	}

	excl, err := os.ReadFile(filepath.Join(ws, ".git", "info", "exclude"))
	if err != nil {
		t.Fatalf("read exclude: %v", err)
	}
	if !strings.Contains(string(excl), "/"+markerRelDir+"/") {
		t.Fatalf("marker not excluded from git; it could reach a commit or a harvest diff.\nexclude: %s", excl)
	}

	sh.Close()
	if _, err := os.Stat(markerDir); !os.IsNotExist(err) {
		t.Fatalf("Close left the marker directory behind in the seat's worktree (%v)", err)
	}
}

func TestScopedHomeEnv_DropsUnlistedVariables(t *testing.T) {
	sh, err := newScopedHome(fenceReadOnly, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("newScopedHome: %v", err)
	}
	defer sh.Close()

	base := []string{
		"HOME=/should/be/overridden",
		"PATH=/usr/bin:/bin",
		"TMPDIR=/tmp",
		"TMPPREFIX=/tmp/evil",
		"TERM=xterm-256color",
		"LANG=en_US.UTF-8",
		"AGY_CLI_DISABLE_AUTO_UPDATE=0",
		"OPENAI_API_KEY=sk-should-not-survive",
		"ANTHROPIC_API_KEY=sk-ant-should-not-survive",
		"SSH_AUTH_SOCK=/tmp/ssh-agent.sock",
		"UNRELATED_APP_HANDLE=lane-sample0065",
		"BEADS_DOLT_PORT=3308",
		"AWS_SECRET_ACCESS_KEY=leak",
	}
	got := sh.Env(base)

	if sh.TmpDir == "" {
		t.Fatal("scoped home has no TmpDir; this test expects the driver-forced TMPDIR and TMPPREFIX")
	}
	wantTmp := sh.TmpDir
	want := map[string]string{
		"HOME":                        sh.Root,
		"PATH":                        "/usr/bin:/bin",
		"TMPDIR":                      wantTmp,
		"TMPPREFIX":                   filepath.Join(wantTmp, "zsh"),
		"TERM":                        "xterm-256color",
		"LANG":                        "en_US.UTF-8",
		"AGY_CLI_DISABLE_AUTO_UPDATE": "1",
	}
	deny := []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "SSH_AUTH_SOCK", "UNRELATED_APP_HANDLE", "BEADS_DOLT_PORT", "AWS_SECRET_ACCESS_KEY"}

	gotMap := make(map[string]string, len(got))
	for _, kv := range got {
		name, val, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("Env produced a malformed entry with no '=': %q", kv)
		}
		if _, dup := gotMap[name]; dup {
			t.Fatalf("Env produced %q twice: %v", name, got)
		}
		gotMap[name] = val
	}
	for name, val := range want {
		if got, ok := gotMap[name]; !ok || got != val {
			t.Errorf("Env: want %s=%q, got %q (present=%v)", name, val, got, ok)
		}
	}
	for _, name := range deny {
		if val, ok := gotMap[name]; ok {
			t.Errorf("Env leaked %s=%q; the secrets allowlist should have dropped it", name, val)
		}
	}
}

func TestScopedHomeEnv_DropsTMPPREFIXWithoutScopedTmpDir(t *testing.T) {
	sh := &scopedHome{Root: t.TempDir(), Mode: fenceReadOnly}
	if sh.TmpDir != "" {
		t.Fatalf("test precondition: TmpDir = %q, want empty", sh.TmpDir)
	}

	env := sh.Env([]string{"PATH=/bin", "TMPPREFIX=/tmp/evil"})
	for _, kv := range env {
		if name, value, ok := strings.Cut(kv, "="); ok && strings.EqualFold(name, "TMPPREFIX") {
			t.Fatalf("Env retained parent TMPPREFIX=%q without a scoped TMPDIR: %v", value, env)
		}
	}
}

func TestVerifyEnvAllowlist_RejectsAnythingOutsideTheList(t *testing.T) {
	ok := []string{"HOME=/x", "AGY_CLI_DISABLE_AUTO_UPDATE=1", "PATH=/bin", "TMPDIR=/tmp", "TMPPREFIX=/tmp/zsh", "TERM=xterm", "LANG=C", "LC_ALL=C", "LC_CTYPE=C"}
	if v := verifyEnvAllowlist(ok); !v.Verified {
		t.Fatalf("allowlisted-only env failed verification: %s", v.Reason)
	}

	leaked := append(slices.Clone(ok), "OPENAI_API_KEY=sk-leak")
	if v := verifyEnvAllowlist(leaked); v.Verified {
		t.Fatalf("verifyEnvAllowlist accepted an env carrying OPENAI_API_KEY, which is outside the allowlist")
	}

	if v := verifyEnvAllowlist([]string{"MALFORMED-NO-EQUALS"}); v.Verified {
		t.Fatalf("verifyEnvAllowlist accepted a malformed env entry with no '='")
	}
}

func TestScopedHomeEnv_DropsGoCachesWithoutWorktreeTmpDir(t *testing.T) {
	sh, err := newScopedHome(fenceReadOnly, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	env := sh.Env([]string{"PATH=/bin", "TMPDIR=/tmp", "TMPPREFIX=/tmp/evil", "GOCACHE=/parent/go-build", "GOTMPDIR=/parent/go-tmp"})
	for _, kv := range env {
		if strings.HasPrefix(kv, "GOCACHE=") || strings.HasPrefix(kv, "GOTMPDIR=") {
			t.Fatalf("Env passed a Go-cache value without a worktree TMPDIR: %v", env)
		}
	}
	if v := verifyWorkspaceGoCaches(env, sh); !v.Verified {
		t.Fatalf("non-worktree TMPDIR env should carry no Go caches: %s", v.Reason)
	}
}

func TestVerifyFence_AgentChecksHardRefuse(t *testing.T) {
	prev := omissionAgentShipped
	omissionAgentShipped = true
	t.Cleanup(func() { omissionAgentShipped = prev })

	ws := t.TempDir()
	sh, err := newScopedHome(fenceReadOnly, t.TempDir(), ws)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sh.Close)
	goodArgs := []string{"-p", "x", "--add-dir", ws, "--agent", sh.AgentID, "--sandbox"}

	t.Run("happy path is verified and not hard-refuse", func(t *testing.T) {
		v := verifyFence(goodArgs, fenceReadOnly, sh, ws)
		if !v.Verified || v.HardRefuse {
			t.Fatalf("want Verified=true HardRefuse=false, got %+v", v)
		}
	})

	t.Run("wrong --agent value hard-refuses", func(t *testing.T) {
		bad := []string{"-p", "x", "--add-dir", ws, "--agent", "some-other-agent", "--sandbox"}
		v := verifyFence(bad, fenceReadOnly, sh, ws)
		if v.Verified || !v.HardRefuse {
			t.Fatalf("want Verified=false HardRefuse=true for a wrong --agent value, got %+v", v)
		}
	})

	t.Run("missing --agent flag hard-refuses", func(t *testing.T) {
		bad := []string{"-p", "x", "--add-dir", ws, "--sandbox"}
		v := verifyFence(bad, fenceReadOnly, sh, ws)
		if v.Verified || !v.HardRefuse {
			t.Fatalf("want Verified=false HardRefuse=true for a missing --agent flag, got %+v", v)
		}
	})

	t.Run("drifted agent.md content hard-refuses", func(t *testing.T) {
		if err := os.WriteFile(sh.AgentPath, []byte("mutated content, not what writeAgent wrote"), 0o600); err != nil {
			t.Fatal(err)
		}
		v := verifyFence(goodArgs, fenceReadOnly, sh, ws)
		if v.Verified || !v.HardRefuse {
			t.Fatalf("want Verified=false HardRefuse=true for drifted agent.md content, got %+v", v)
		}
		if err := os.WriteFile(sh.AgentPath, wantAgentFrontmatter(fenceReadOnly, sh.AgentID), 0o600); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("pre-existing checks still degrade, not hard-refuse", func(t *testing.T) {
		bad := []string{"-p", "x", "--add-dir", ws, "--agent", sh.AgentID, "--sandbox", "--dangerously-skip-permissions"}
		v := verifyFence(bad, fenceReadOnly, sh, ws)
		if v.Verified {
			t.Fatalf("want Verified=false for --dangerously-skip-permissions alongside --sandbox")
		}
		if v.HardRefuse {
			t.Fatalf("pre-existing check must NOT set HardRefuse (D-sample0113 scopes hard-refuse to the two NEW checks only), got %+v", v)
		}
	})
}

func TestVerifyOuterWrapper_HardRefuseCases(t *testing.T) {
	ws := t.TempDir()
	sh, err := newScopedHome(fenceWorkspaceWrite, t.TempDir(), ws)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sh.Close)
	profilePath, err := sh.materializeOuterProfile()
	if err != nil {
		t.Fatal(err)
	}
	tmpdirReal := t.TempDir()
	spawnPath, err := lookPathSandboxExec()
	if err != nil {
		if runtime.GOOS != "darwin" {
			t.Skipf("sandbox-exec is darwin-only: %v", err)
		}
		t.Fatal(err)
	}

	t.Run("happy path verifies", func(t *testing.T) {
		v := verifyOuterWrapper(spawnPath, profilePath, ws, sh.Root, tmpdirReal)
		if !v.Verified {
			t.Fatalf("want verified, got %q", v.Reason)
		}
		if v.HardRefuse {
			t.Fatalf("a VERIFIED verdict must never also set HardRefuse")
		}
	})

	t.Run("wrong spawn path hard-refuses (spec §3.2: exec.Cmd.Path must BE sandbox-exec)", func(t *testing.T) {
		v := verifyOuterWrapper("/usr/bin/agy", profilePath, ws, sh.Root, tmpdirReal)
		if v.Verified || !v.HardRefuse {
			t.Fatalf("want Verified=false HardRefuse=true, got %+v", v)
		}
	})

	t.Run("drifted profile bytes hard-refuse (spec §3.1 item 1)", func(t *testing.T) {
		mutated := filepath.Join(t.TempDir(), "mutated.sb")
		if err := os.WriteFile(mutated, []byte("(version 1)\n(allow default)\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		v := verifyOuterWrapper(spawnPath, mutated, ws, sh.Root, tmpdirReal)
		if v.Verified || !v.HardRefuse {
			t.Fatalf("want Verified=false HardRefuse=true for a profile whose bytes don't match the embedded one, got %+v", v)
		}
	})

	t.Run("missing -D parameter hard-refuses", func(t *testing.T) {
		v := verifyOuterWrapper(spawnPath, profilePath, "", sh.Root, tmpdirReal)
		if v.Verified || !v.HardRefuse {
			t.Fatalf("want Verified=false HardRefuse=true for an empty WORKTREE param, got %+v", v)
		}
	})

	t.Run("sandbox-exec unresolvable hard-refuses, not verifies-clean-then-fails-at-exec", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		oldFallback := sandboxExecFallbackPath
		sandboxExecFallbackPath = filepath.Join(t.TempDir(), "sandbox-exec-does-not-exist")
		t.Cleanup(func() { sandboxExecFallbackPath = oldFallback })

		if _, err := lookPathSandboxExec(); err == nil {
			t.Fatalf("lookPathSandboxExec: want an error when neither PATH nor the fallback resolve, got a path with no error")
		}
		v := verifyOuterWrapper(spawnPath, profilePath, ws, sh.Root, tmpdirReal)
		if v.Verified || !v.HardRefuse {
			t.Fatalf("want Verified=false HardRefuse=true when sandbox-exec cannot be resolved at all, got %+v", v)
		}
	})
}

func TestOuterWrapperEnabled_KillSwitch(t *testing.T) {
	if wrapperWrapperShipped {
		t.Fatal("wrapperWrapperShipped is true: the outer Seatbelt wrapper would now activate on darwin. " +
			"Before flipping this, re-run TestGeminiFence_OmissionWrapper_BuildLane's shell-path legs (E/F) live and confirm " +
			"the sandboxed shell tool still works under the wrapper — the build lane that added this switch measured " +
			"it BROKEN (sandbox_apply: Operation not permitted) via nested sandbox-exec. Update this test once re-verified.")
	}
	if outerWrapperEnabled(shippedPlatform) {
		t.Fatal("outerWrapperEnabled(darwin) returned true while wrapperWrapperShipped is false — the kill switch is not wired")
	}
	if outerWrapperEnabled("linux") {
		t.Fatal("outerWrapperEnabled must never be true on a non-darwin platform (spec §6)")
	}
}

func TestScopedHomeClose_RemovesTheWorkspaceAgent(t *testing.T) {
	prev := omissionAgentShipped
	omissionAgentShipped = true
	t.Cleanup(func() { omissionAgentShipped = prev })

	ws := t.TempDir()
	keep := filepath.Join(ws, ".agents", "keep.txt")
	if err := os.MkdirAll(filepath.Dir(keep), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, []byte("caller's own file"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh, err := newScopedHome(fenceWorkspaceWrite, t.TempDir(), ws)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sh.AgentPath); err != nil {
		t.Fatalf("precondition: agent.md not written: %v", err)
	}
	sh.Close()
	if _, err := os.Stat(sh.AgentDir); !os.IsNotExist(err) {
		t.Fatalf("Close left the agent dir %s in the workspace (err=%v)", sh.AgentDir, err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("Close removed a file it did not write: %v", err)
	}
}

func TestSetLinuxTmpDir(t *testing.T) {
	prev := tmpdirPlatform
	t.Cleanup(func() { tmpdirPlatform = prev })

	ws := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", ws).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	tmpdirPlatform = "linux"
	hire, err := newScopedHome(fenceWorkspaceWrite, t.TempDir(), ws)
	if err != nil {
		t.Fatal(err)
	}
	// Under the worktree, never the worktree itself (seat
	// temp files would sit in `git status`) nor an ancestor (the
	// parent turns writable and the worktree read-only).
	if want := filepath.Join(hire.Workspace, peerTmpRelDir); hire.TmpDir != want {
		t.Fatalf("hire TmpDir = %q, want %q", hire.TmpDir, want)
	}
	if fi, err := os.Stat(hire.TmpDir); err != nil || !fi.IsDir() || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o700) {
		t.Fatalf("hire TmpDir not created 0700: %v %v", fi, err)
	}
	dropping := filepath.Join(hire.TmpDir, "unleash-repo-schema-v1-codeium-language-server.json")
	if err := os.WriteFile(dropping, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(hire.TmpDir, "tmp.XXXX"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		filepath.Join(hire.TmpDir, "go-build", "cache-entry"),
		filepath.Join(hire.TmpDir, "go-tmp", "temp-entry"),
	} {
		if err := os.WriteFile(path, []byte("cache bytes\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "-C", ws, "status", "--porcelain", "--untracked-files=all").CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("hire TMPDIR contents show in git status (err=%v): %q", err, out)
	}
	env := hire.Env([]string{"TMPDIR=/tmp", "PATH=/bin"})
	if v := verifyLinuxTmpDir(env, hire, "linux"); !v.Verified {
		t.Fatalf("hire env failed its own TMPDIR/TMPPREFIX check: %s", v.Reason)
	}
	if v := verifyWorkspaceGoCaches(env, hire); !v.Verified {
		t.Fatalf("hire env failed its own Go cache check: %s", v.Reason)
	}
	for _, want := range []string{
		filepath.Join(hire.TmpDir, "go-build"),
		filepath.Join(hire.TmpDir, "go-tmp"),
	} {
		if fi, err := os.Stat(want); err != nil || !fi.IsDir() || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o700) {
			t.Fatalf("hire Go cache directory %q not created 0700: %v %v", want, fi, err)
		}
	}
	for _, want := range []string{
		"GOCACHE=" + filepath.Join(hire.TmpDir, "go-build"),
		"GOTMPDIR=" + filepath.Join(hire.TmpDir, "go-tmp"),
	} {
		if !slices.Contains(env, want) {
			t.Fatalf("hire env missing driver-authored %q: %v", want, env)
		}
	}
	parentCaches := hire.Env([]string{"PATH=/bin", "GOCACHE=/parent/go-build", "GOTMPDIR=/parent/go-tmp"})
	for _, unwanted := range []string{"GOCACHE=/parent/go-build", "GOTMPDIR=/parent/go-tmp"} {
		if slices.Contains(parentCaches, unwanted) {
			t.Fatalf("hire env passed through parent cache %q: %v", unwanted, parentCaches)
		}
	}
	if v := verifyWorkspaceGoCaches([]string{"GOCACHE=/wrong", "GOTMPDIR=" + filepath.Join(hire.TmpDir, "go-tmp")}, hire); v.Verified {
		t.Fatal("verifyWorkspaceGoCaches accepted the wrong GOCACHE at spawn")
	}
	if v := verifyLinuxTmpDir([]string{"TMPDIR=" + hire.TmpDir}, hire, "linux"); v.Verified {
		t.Fatal("verifyLinuxTmpDir accepted a hire env missing TMPPREFIX")
	}
	if v := verifyLinuxTmpDir([]string{"TMPDIR=/tmp"}, hire, "linux"); v.Verified {
		t.Fatal("verifyLinuxTmpDir accepted TMPDIR=/tmp for a hire engagement")
	}
	if v := verifyLinuxTmpDir([]string{"TMPDIR=" + ws}, hire, "linux"); v.Verified {
		t.Fatal("verifyLinuxTmpDir accepted TMPDIR=<the worktree itself> for a hire engagement")
	}
	if v := verifyLinuxTmpDir(append(env, "TMPDIR=/tmp"), hire, "linux"); v.Verified {
		t.Fatal("verifyLinuxTmpDir accepted a duplicated TMPDIR")
	}
	hire.Close()
	if _, err := os.Stat(filepath.Join(ws, peerTmpRelDir)); err == nil {
		t.Fatal("Close left the hire TMPDIR in the worktree")
	}

	ask, err := newScopedHome(fenceReadOnly, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ask.Close()
	if want := filepath.Join(ask.Root, "tmp"); ask.TmpDir != want {
		t.Fatalf("ask TmpDir = %q, want %q", ask.TmpDir, want)
	}
	if fi, err := os.Stat(ask.TmpDir); err != nil || !fi.IsDir() {
		t.Fatalf("ask TmpDir not created: %v", err)
	}

	tmpdirPlatform = "darwin"
	mac, err := newScopedHome(fenceWorkspaceWrite, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer mac.Close()
	if want := filepath.Join(mac.Workspace, peerTmpRelDir); mac.TmpDir != want {
		t.Fatalf("darwin hire TmpDir = %q, want %q", mac.TmpDir, want)
	}
	if v := verifyLinuxTmpDir(mac.Env([]string{"TMPDIR=/var/folders/x/T/"}), mac, "darwin"); !v.Verified {
		t.Fatalf("darwin hire env failed its own TMPDIR/TMPPREFIX check: %s", v.Reason)
	}
	if v := verifyLinuxTmpDir([]string{"TMPDIR=/var/folders/x/T/"}, mac, "darwin"); v.Verified {
		t.Fatal("verifyLinuxTmpDir accepted the default darwin TMPDIR for a hire engagement")
	}
	tmpdirPlatform = "windows"
	if v := verifyLinuxTmpDir(nil, mac, "windows"); !v.Verified {
		t.Fatalf("windows is checked by verifyWindowsTempDir, not here: %s", v.Reason)
	}
}

func TestSetLinuxTmpDir_RefusesPreplantedPeerTmpSymlink(t *testing.T) {
	prev := tmpdirPlatform
	t.Cleanup(func() { tmpdirPlatform = prev })
	tmpdirPlatform = "linux"

	workspace := t.TempDir()
	target := t.TempDir()
	planted := filepath.Join(workspace, peerTmpRelDir)
	requireGeminiSymlink(t, target, planted)

	sh, err := newScopedHome(fenceWorkspaceWrite, t.TempDir(), workspace)
	if err == nil {
		sh.Close()
		t.Fatal("newScopedHome accepted a .peer-tmp symlink outside the worktree")
	}
	if !strings.Contains(err.Error(), "is not a plain folder inside") {
		t.Fatalf("newScopedHome error = %v, want symlink refusal", err)
	}
	if info, err := os.Lstat(planted); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("planted .peer-tmp symlink was changed: info=%v err=%v", info, err)
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		t.Fatalf("read external symlink target: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("refused setup created files through .peer-tmp symlink: %v", entries)
	}
}

func TestSetLinuxTmpDir_RefusesPreplantedGoCacheSymlink(t *testing.T) {
	prev := tmpdirPlatform
	t.Cleanup(func() { tmpdirPlatform = prev })
	tmpdirPlatform = "linux"

	for _, cacheDir := range []string{"go-build", "go-tmp"} {
		t.Run(cacheDir, func(t *testing.T) {
			workspace := t.TempDir()
			if err := os.MkdirAll(filepath.Join(workspace, peerTmpRelDir), 0o700); err != nil {
				t.Fatalf("create .peer-tmp: %v", err)
			}
			target := t.TempDir()
			planted := filepath.Join(workspace, peerTmpRelDir, cacheDir)
			requireGeminiSymlink(t, target, planted)

			sh, err := newScopedHome(fenceWorkspaceWrite, t.TempDir(), workspace)
			if err == nil {
				sh.Close()
				t.Fatalf("newScopedHome accepted a %s symlink outside the worktree", cacheDir)
			}
			if !strings.Contains(err.Error(), "is not a plain folder inside") {
				t.Fatalf("newScopedHome error = %v, want symlink refusal", err)
			}
			entries, err := os.ReadDir(target)
			if err != nil {
				t.Fatalf("read external symlink target: %v", err)
			}
			if len(entries) != 0 {
				t.Fatalf("refused setup created files through %s symlink: %v", cacheDir, entries)
			}
		})
	}
}

func TestLinuxTmpExcludedFromGit_LinkedWorktree(t *testing.T) {
	prev := tmpdirPlatform
	t.Cleanup(func() { tmpdirPlatform = prev })
	tmpdirPlatform = "linux"

	repo := t.TempDir()
	ws := filepath.Join(t.TempDir(), "wt")
	for _, args := range [][]string{
		{"init", "-q", repo},
		{"-C", repo, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "base"},
		{"-C", repo, "worktree", "add", "-q", "--detach", ws},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	seatfile.TrustGit(ws)
	hire, err := newScopedHome(fenceWorkspaceWrite, t.TempDir(), ws)
	if err != nil {
		t.Fatal(err)
	}
	defer hire.Close()
	if err := os.WriteFile(filepath.Join(hire.TmpDir, "tmp.seat"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", ws, "status", "--porcelain", "--untracked-files=all").CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("linked worktree: hire TMPDIR contents show in git status (err=%v): %q", err, out)
	}
}

func TestBuildLinuxSpawn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bwrap spawn is Linux-only; its fixture is a POSIX script")
	}
	prevMasks, prevB, prevWSL, prevWSLPath := linuxSocketMasksFn, bwrapLookPath, linuxWSLInfo, outerfence.WSLGuardPathExists
	t.Cleanup(func() {
		linuxSocketMasksFn, bwrapLookPath, linuxWSLInfo, outerfence.WSLGuardPathExists = prevMasks, prevB, prevWSL, prevWSLPath
	})
	withUsernsProbe(t, usernsProbe{})
	linuxWSLInfo = func() wsl.Info { return wsl.Info{} }
	outerfence.WSLGuardPathExists = func(path string) bool { return path == "/run/WSL" }

	sock := "/fixture/docker.sock"
	linuxSocketMasksFn = func() []string { return []string{sock} }
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	bwrapLookPath = func() (string, error) { return "/usr/bin/bwrap", nil }
	sp, err := buildLinuxSpawn(fenceWorkspaceWrite, "", filepath.Join(bin, "agy"), []string{"-p", "x"})
	if err != nil {
		t.Fatal(err)
	}
	if sp.Path != "/usr/bin/bwrap" || !sp.wrapped() || !containsSeq(sp.Args, "--ro-bind", "/dev/null", sock) {
		t.Fatalf("socket present: want bwrap masking %s, got %s %q", sock, sp.Path, sp.Args)
	}
	if sp.wrapper != outerWrapperLinuxBwrap {
		t.Fatalf("socket present: wrapper kind = %d, want Linux bwrap", sp.wrapper)
	}
	if !containsSeq(sp.Args, "--", filepath.Join(bin, "agy"), "-p", "x") {
		t.Fatalf("agy argv not carried after --: %q", sp.Args)
	}
	if v := verifyLinuxWrapper(sp); !v.Verified {
		t.Fatalf("own spawn failed verification: %s", v.Reason)
	}
	broken := sp
	broken.Args = slices.DeleteFunc(slices.Clone(sp.Args), func(a string) bool { return a == sock })
	if v := verifyLinuxWrapper(broken); v.Verified || !v.HardRefuse {
		t.Fatal("verifyLinuxWrapper accepted an argv that no longer masks the socket")
	}

	bwrapLookPath = func() (string, error) { return "", exec.ErrNotFound }
	if _, err := buildLinuxSpawn(fenceWorkspaceWrite, "", filepath.Join(bin, "agy"), nil); err == nil {
		t.Fatal("hire with a socket and no bwrap must refuse")
	}
	if sp, err := buildLinuxSpawn(fenceReadOnly, "", filepath.Join(bin, "agy"), []string{"-p"}); err != nil || sp.wrapped() || sp.Path != filepath.Join(bin, "agy") {
		t.Fatalf("ask with no bwrap: want bare agy, got %+v %v", sp, err)
	}

	linuxSocketMasksFn = func() []string { return nil }
	if sp, err := buildLinuxSpawn(fenceWorkspaceWrite, "", filepath.Join(bin, "agy"), []string{"-p"}); err != nil || sp.wrapped() {
		t.Fatalf("no socket: want bare agy, got %+v %v", sp, err)
	}
	if sp, err := buildLinuxSpawn(fenceWorkspaceWrite, "\x00", filepath.Join(bin, "agy"), []string{"-p"}); err == nil {
		t.Fatalf("a hire whose .git file cannot be read must refuse without bwrap, got %+v", sp)
	}
	bwrapLookPath = func() (string, error) { return "/usr/bin/bwrap", nil }
	sp, err = buildLinuxSpawnWithWSL(fenceReadOnly, "", filepath.Join(bin, "agy"), []string{"-p"}, true)
	if err != nil || !sp.wrapped() || !sp.bwrapWSL || !containsSeq(sp.Args, "--tmpfs", "/run/WSL") {
		t.Fatalf("WSL ask must request the bwrap interop guard, got %+v %v", sp, err)
	}
	guarded := outerSpawn{wrapper: outerWrapperLinuxBwrap, bwrapWSL: true, Args: []string{"--tmpfs", "/run/WSL"}}
	if v := verifyLinuxWrapper(guarded); !v.Verified {
		t.Fatalf("WSL verifier rejected the /run/WSL guard: %+v", v)
	}
	guarded.Args = nil
	if v := verifyLinuxWrapper(guarded); v.Verified || !v.HardRefuse {
		t.Fatalf("WSL verifier accepted a bwrap argv without the /run/WSL guard: %+v", v)
	}
	bwrapLookPath = func() (string, error) { return "", exec.ErrNotFound }
	if _, err := buildLinuxSpawnWithWSL(fenceReadOnly, "", filepath.Join(bin, "agy"), nil, true); err == nil {
		t.Fatal("WSL ask without bwrap must refuse rather than expose interop")
	}

	outerfence.WSLGuardPathExists = func(string) bool { return false }
	bwrapLookPath = func() (string, error) { return "/usr/bin/bwrap", nil }
	linuxSocketMasksFn = func() []string { return []string{sock} }
	sp, err = buildLinuxSpawnWithWSLInfo(fenceReadOnly, "", filepath.Join(bin, "agy"), []string{"-p"}, wsl.Info{Detected: true})
	if err != nil || !sp.wrapped() || sp.bwrapWSL || containsSeq(sp.Args, "--tmpfs", "/run/WSL") {
		t.Fatalf("WSL container without interop socket built the wrong wrapper: %+v %v", sp, err)
	}
	if v := verifyLinuxWrapper(sp); !v.Verified {
		t.Fatalf("WSL container wrapper without an unavailable socket mask failed verification: %+v", v)
	}
	linuxSocketMasksFn = func() []string { return nil }
	bwrapLookPath = func() (string, error) { return "", exec.ErrNotFound }
	sp, err = buildLinuxSpawnWithWSLInfo(fenceReadOnly, "", filepath.Join(bin, "agy"), []string{"-p"}, wsl.Info{Detected: true})
	if err != nil || sp.wrapped() || sp.Path != filepath.Join(bin, "agy") {
		t.Fatalf("WSL kernel container without interop must retain the bare ask path: %+v %v", sp, err)
	}
}

func TestFinalizeFence_LinkedWorktreeGitOnlyUsesLinuxVerifier(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the composed bwrap/finalize path is Linux-specific")
	}
	prevMasks, prevB := linuxSocketMasksFn, bwrapLookPath
	linuxSocketMasksFn = func() []string { return nil }
	bwrapLookPath = func() (string, error) { return "/usr/bin/bwrap", nil }
	t.Cleanup(func() { linuxSocketMasksFn, bwrapLookPath = prevMasks, prevB })
	withUsernsProbe(t, usernsProbe{Ran: true, OK: true})

	repo := t.TempDir()
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git(repo, "init", "-q", "-b", "main")
	git(repo, "config", "user.email", "test@example.invalid")
	git(repo, "config", "user.name", "gemini fence test")
	if err := os.WriteFile(filepath.Join(repo, "seed"), []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(repo, "add", "seed")
	git(repo, "commit", "-qm", "seed")
	worktree := filepath.Join(t.TempDir(), "lane")
	git(repo, "worktree", "add", "-q", "-b", "lane", worktree, "HEAD")
	gitFile := filepath.Join(worktree, ".git")
	if fi, err := os.Lstat(gitFile); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("fixture .git is not a real linked-worktree pointer file: %v %v", fi, err)
	}

	stderr := &strings.Builder{}
	d := newTestDriver(Config{
		WorkspaceWrite: true,
		RealHome:       t.TempDir(),
		Stderr:         stderr,
		Environ:        func() []string { return []string{"PATH=/usr/bin"} },
	})
	sh, err := d.prepareFence(worktree)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sh.Close)
	args := fenceRelevantArgs(fenceWorkspaceWrite, worktree, sh.AgentID)
	spawn, err := buildLinuxSpawn(fenceWorkspaceWrite, worktree, "/usr/bin/agy-fixture", args)
	if err != nil {
		t.Fatal(err)
	}
	if spawn.wrapper != outerWrapperLinuxBwrap || len(spawn.bwrapMasks) != 0 {
		t.Fatalf("git-only fixture built the wrong wrapper: %+v", spawn)
	}
	if !containsSeq(spawn.Args, "--ro-bind", gitFile, gitFile) {
		t.Fatalf("git-only wrapper does not bind .git read-only: %q", spawn.Args)
	}

	_, verdict := d.finalizeFence(args, fenceWorkspaceWrite, sh, worktree, spawn)
	if !verdict.Verified {
		t.Fatalf("git-only bwrap spawn failed composed finalizeFence verification: %+v\nstderr: %s", verdict, stderr)
	}

	broken := spawn
	broken.Args = slices.DeleteFunc(slices.Clone(spawn.Args), func(arg string) bool { return arg == gitFile })
	if v := verifyLinuxWrapper(broken); v.Verified || !v.HardRefuse {
		t.Fatalf("Linux verifier accepted a wrapper without the read-only .git bind: %+v", v)
	}
}

func TestAnUnlimitedLinuxJobHidesFilesInSystemFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs /etc/hosts")
	}
	sh := &scopedHome{Mode: fenceWorkspaceWrite, hidden: []string{"/etc/hosts", "/home/u/.ssh"}}
	wrapped := outerSpawn{Path: "bwrap", Args: outerfence.LinuxBwrapArgv(nil, nil, "agy"), wrapper: outerWrapperLinuxBwrap}
	got, err := hideSystemFiles(wrapped, sh)
	if err != nil || !containsSeq(got.Args, "--ro-bind", "/dev/null", "/etc/hosts", "--", "agy") || slices.Contains(got.Args, "/home/u/.ssh") {
		t.Fatalf("%q, %v", got.Args, err)
	}
	got.Args = wrapped.Args
	if v := verifyLinuxWrapper(got); v.Verified || !strings.Contains(v.Reason, "credential") {
		t.Errorf("a launch that lost the rule was accepted: %+v", v)
	}
	if _, err := hideSystemFiles(outerSpawn{Path: "agy"}, sh); err == nil {
		t.Error("a hire started without the wrapper that hides the file")
	}
	sh.hidden = nil
	if got, err := hideSystemFiles(outerSpawn{Path: "agy"}, sh); err != nil || got.Path != "agy" {
		t.Errorf("nothing to hide: %+v, %v", got, err)
	}
}
