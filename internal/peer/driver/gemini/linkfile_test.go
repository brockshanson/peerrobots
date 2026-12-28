package gemini

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var errNoLink = errors.New("link refused by test seam")

func refuse(string, string) error { return errNoLink }

func withLinkSeams(t *testing.T, sym, hard func(string, string) error) {
	t.Helper()
	origSym, origHard := symlinkFile, hardlinkFile
	symlinkFile, hardlinkFile = sym, hard
	t.Cleanup(func() { symlinkFile, hardlinkFile = origSym, origHard })
}

func TestLinkOrCopy_FallbackChain(t *testing.T) {
	cases := []struct {
		name      string
		sym, hard func(string, string) error
		want      linkMethod
	}{
		{"hardlink when symlink is refused", refuse, os.Link, linkHardlink},
		{"copy when both links are refused", refuse, refuse, linkCopy},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withLinkSeams(t, tc.sym, tc.hard)
			dir := t.TempDir()
			src := filepath.Join(dir, "token")
			if err := os.WriteFile(src, []byte("secret"), 0o600); err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(dir, "linked")
			got, err := linkOrCopy(src, dst)
			if err != nil || got != tc.want {
				t.Fatalf("linkOrCopy = %q, %v; want %q", got, err, tc.want)
			}
			if b, err := os.ReadFile(dst); err != nil || string(b) != "secret" {
				t.Fatalf("dst = %q, %v", b, err)
			}
		})
	}
}

func TestLinkOrCopy_RemovesCopyWhenACLSetupFails(t *testing.T) {
	withLinkSeams(t, refuse, refuse)
	orig := restrictPrivateCopyACL
	restrictPrivateCopyACL = func(string) error { return errors.New("test ACL refusal") }
	t.Cleanup(func() { restrictPrivateCopyACL = orig })
	copied := false
	origCopy := copyFileContent
	copyFileContent = func(io.Writer, io.Reader) (int64, error) {
		copied = true
		return 0, nil
	}
	t.Cleanup(func() { copyFileContent = origCopy })

	dir := t.TempDir()
	src := filepath.Join(dir, "token")
	if err := os.WriteFile(src, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "copied-token")
	if _, err := linkOrCopy(src, dst); err == nil || !strings.Contains(err.Error(), "test ACL refusal") {
		t.Fatalf("linkOrCopy ACL failure = %v, want wrapped test ACL refusal", err)
	}
	if copied {
		t.Fatal("private-copy content was read before its ACL was established")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("private copy survived its ACL failure: %v", err)
	}
}

func TestNewScopedHome_NoSymlinkPrivilege(t *testing.T) {
	withTmpdirPlatform(t, "linux")
	withLinkSeams(t, refuse, refuse)
	realHome := t.TempDir()
	tok := filepath.Join(realHome, oauthTokenRelPath)
	if err := os.MkdirAll(filepath.Dir(tok), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tok, []byte("oauth"), 0o600); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	sh, err := newScopedHomeForVersion(fenceWorkspaceWrite, realHome, workspace, "1.5.30")
	if err != nil {
		t.Fatalf("newScopedHome without symlinks: %v", err)
	}
	if sh.TokenLink != linkCopy || sh.MarkerLink != linkCopy {
		t.Fatalf("TokenLink=%q MarkerLink=%q, want copy for both", sh.TokenLink, sh.MarkerLink)
	}
	copied := filepath.Join(sh.Root, oauthTokenRelPath)
	if b, err := os.ReadFile(copied); err != nil || string(b) != "oauth" {
		t.Fatalf("token copy = %q, %v", b, err)
	}
	sh.Close()
	if _, err := os.Stat(copied); !os.IsNotExist(err) {
		t.Fatalf("token copy survived Close: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workspace, markerRelDir)); !os.IsNotExist(err) {
		t.Fatalf("marker survived Close: %v", err)
	}
	if b, err := os.ReadFile(tok); err != nil || string(b) != "oauth" {
		t.Fatalf("the real token must be untouched: %q, %v", b, err)
	}
}

func TestSweepStaleScopedHomes(t *testing.T) {
	tmp := t.TempDir()
	mk := func(name, pid string) string {
		dir := filepath.Join(tmp, scopedHomePrefix+name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ownerPidFile), []byte(pid), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	dead, live := mk("dead", "4242"), mk("live", "4343")
	other := filepath.Join(tmp, "not-ours")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	orig := pidAlive
	pidAlive = func(pid int) bool { return pid == 4343 }
	t.Cleanup(func() { pidAlive = orig })

	sweepStaleScopedHomes(tmp)
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Errorf("home of a dead owner survived the sweep: %v", err)
	}
	for _, keep := range []string{live, other} {
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("%s must survive the sweep: %v", keep, err)
		}
	}
}

func TestScopedEnv_RedirectsEveryHomeVar(t *testing.T) {
	sh := &scopedHome{Root: filepath.Join(t.TempDir(), "scoped")}
	base := []string{"PATH=/bin", "HOME=/real/home", "USERPROFILE=/real/profile"}
	env := sh.Env(base)
	if v := verifyHomeRedirect(env, sh.Root); !v.Verified {
		t.Fatalf("scoped env failed its own redirect check: %s", v.Reason)
	}
	if v := verifyEnvAllowlist(env); !v.Verified {
		t.Fatalf("scoped env failed the allowlist: %s", v.Reason)
	}
	for _, name := range homeRedirectVars {
		var stripped []string
		for _, kv := range env {
			if n, _, _ := strings.Cut(kv, "="); n != name {
				stripped = append(stripped, kv)
			}
		}
		v := verifyHomeRedirect(append(stripped, name+"=/real"), sh.Root)
		if v.Verified || !v.HardRefuse {
			t.Fatalf("%s pointing outside the scoped HOME: verdict %+v, want a HardRefuse", name, v)
		}
	}
}
