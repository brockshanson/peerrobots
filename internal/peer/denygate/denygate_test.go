package denygate

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func requireDenygateSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("creating a symlink requires Windows Developer Mode or SeCreateSymbolicLinkPrivilege: %v", err)
		}
		t.Fatal(err)
	}
}

func testList(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(realTempDir(t), "deny.conf")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	oldPath, oldOwnership := denyListPath, denyListOwnership
	denyListPath = path
	denyListOwnership = func(os.FileInfo) error { return nil }
	t.Cleanup(func() { denyListPath, denyListOwnership = oldPath, oldOwnership })
	return path
}

func TestMarkerInAncestorRefusesStart(t *testing.T) {
	root := realTempDir(t)
	cwd := filepath.Join(root, "nested", "deeper")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".peerrobots.deny"), []byte("hold"), 0o600); err != nil {
		t.Fatal(err)
	}
	refusal := Check(cwd, nil)
	if refusal == nil || refusal.Code != CodeMarker || refusal.Path != root || refusal.Rule != filepath.Join(root, ".peerrobots.deny") {
		t.Fatalf("marker refusal = %#v", refusal)
	}
}

func TestAttachmentUnderDeniedDirectoryRefusesStart(t *testing.T) {
	root := realTempDir(t)
	blocked := filepath.Join(root, "blocked")
	if err := os.MkdirAll(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	attachment := filepath.Join(blocked, "input.txt")
	if err := os.WriteFile(attachment, []byte("input"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, ".peerrobots.deny"), []byte("hold"), 0o600); err != nil {
		t.Fatal(err)
	}
	refusal := Check(root, []string{attachment})
	if refusal == nil || refusal.Code != CodeMarker || refusal.Path != blocked {
		t.Fatalf("attachment refusal = %#v", refusal)
	}
}

func TestAttachmentDirectoryMarkerRefusesStart(t *testing.T) {
	root := realTempDir(t)
	attachment := filepath.Join(root, "attachment")
	if err := os.Mkdir(attachment, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(attachment, ".peerrobots.deny"), []byte("hold"), 0o600); err != nil {
		t.Fatal(err)
	}
	refusal := Check(root, []string{attachment})
	if refusal == nil || refusal.Code != CodeMarker || refusal.Path != attachment {
		t.Fatalf("attachment directory refusal = %#v", refusal)
	}
}

func TestMissingAttachmentResolvesExistingSymlinkParent(t *testing.T) {
	root := realTempDir(t)
	blocked := filepath.Join(root, "blocked")
	if err := os.Mkdir(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, ".peerrobots.deny"), []byte("hold"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	requireDenygateSymlink(t, blocked, link)
	refusal := Check(root, []string{filepath.Join(link, "missing.txt")})
	if refusal == nil || refusal.Code != CodeMarker || refusal.Path != blocked {
		t.Fatalf("symlink-parent refusal = %#v", refusal)
	}
}

func TestGlobMatchesResolvedAttachmentAndAncestors(t *testing.T) {
	root := realTempDir(t)
	blocked := filepath.Join(root, "blocked", "child")
	if err := os.MkdirAll(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	attachment := filepath.Join(blocked, "input.txt")
	if err := os.WriteFile(attachment, []byte("input"), 0o600); err != nil {
		t.Fatal(err)
	}
	testList(t, "# operator rules\n\n"+filepath.ToSlash(filepath.Join(root, "**", "blocked"))+"\n")
	refusal := Check(root, []string{attachment})
	if refusal == nil || refusal.Code != CodeGlob || refusal.Path != filepath.Join(root, "blocked") || !strings.Contains(refusal.Rule, "**") {
		t.Fatalf("glob refusal = %#v", refusal)
	}
}

func TestGlobMatchesWorkingDirectory(t *testing.T) {
	root := realTempDir(t)
	cwd := filepath.Join(root, "blocked", "child")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	testList(t, filepath.ToSlash(filepath.Join(root, "**", "blocked"))+"\n")
	refusal := Check(cwd, nil)
	if refusal == nil || refusal.Code != CodeGlob || refusal.Path != filepath.Join(root, "blocked") {
		t.Fatalf("cwd glob refusal = %#v", refusal)
	}
}

func TestMalformedListRefusesEveryStart(t *testing.T) {
	testList(t, "relative/path\n")
	for _, cwd := range []string{realTempDir(t), realTempDir(t)} {
		refusal := Check(cwd, nil)
		if refusal == nil || refusal.Code != CodeInvalid || !strings.Contains(refusal.Error(), "line 1") {
			t.Fatalf("malformed list refusal = %#v", refusal)
		}
	}
}

func TestNonRegularListRefusesStart(t *testing.T) {
	path := testList(t, "/allowed/**\n")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	refusal := Check(realTempDir(t), nil)
	if refusal == nil || refusal.Code != CodeInvalid || !strings.Contains(refusal.Error(), "not a regular file") {
		t.Fatalf("non-regular list refusal = %#v", refusal)
	}
}

func TestUnreadableListRefusesStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not use Unix deny-list permissions")
	}
	path := testList(t, "/allowed/**\n")
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("test process can read mode 000 deny list")
	}
	refusal := Check(realTempDir(t), nil)
	if refusal == nil || refusal.Code != CodeInvalid || !strings.Contains(refusal.Error(), "permission") {
		t.Fatalf("unreadable list refusal = %#v", refusal)
	}
}

func TestInsecurePermissionsRefuseStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not use Unix deny-list permissions")
	}
	path := testList(t, "/allowed/**\n")
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
	old := denyListOwnership
	denyListOwnership = checkDenyListOwnership
	t.Cleanup(func() { denyListOwnership = old })
	refusal := Check(realTempDir(t), nil)
	if refusal == nil || refusal.Code != CodeInvalid || !strings.Contains(refusal.Error(), "writable by group or other") {
		t.Fatalf("insecure list refusal = %#v", refusal)
	}
}

func TestMissingListAllowsStart(t *testing.T) {
	oldPath, oldOwnership := denyListPath, denyListOwnership
	denyListPath = filepath.Join(realTempDir(t), "missing.conf")
	denyListOwnership = func(os.FileInfo) error { return errors.New("must not inspect missing list") }
	t.Cleanup(func() { denyListPath, denyListOwnership = oldPath, oldOwnership })
	cwd := realTempDir(t)
	if refusal := Check(cwd, nil); refusal != nil {
		t.Fatalf("missing list refusal = %#v", refusal)
	}
	status := Inspect(cwd)
	if status.Present || !status.Valid || status.RuleCount != 0 || status.CWDDenied {
		t.Fatalf("missing list status = %#v", status)
	}
}

func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
