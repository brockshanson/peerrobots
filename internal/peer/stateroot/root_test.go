package stateroot

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestResolver_Precedence(t *testing.T) {
	cwd, gitRoot := "/work/sub", "/repo"
	if runtime.GOOS == "windows" {
		cwd, gitRoot = `C:\work\sub`, `C:\repo`
	}
	for _, tc := range []struct {
		name, override, git, want string
		fail                      bool
	}{{"override", "custom", gitRoot, filepath.Join(cwd, "custom"), false}, {"git", "", gitRoot + "\n", filepath.Join(gitRoot, ".peerrobots"), false}, {"no repo", "", "", filepath.Join(cwd, ".peerrobots"), true}} {
		t.Run(tc.name, func(t *testing.T) {
			r := Resolver{Getenv: func(k string) string {
				if k == "PEERROBOTS_DIR" {
					return tc.override
				}
				return ""
			}, Getwd: func() (string, error) { return cwd, nil }, Git: func(string) (string, error) {
				if tc.fail {
					return "", errors.New("no repo")
				}
				return tc.git, nil
			}, NoRepoFallback: func(string) string { return "" }}
			if got := r.Resolve(); got != tc.want {
				t.Fatalf("resolver precedence: got %q want %q", got, tc.want)
			}
		})
	}
}
func TestLegacyAliasWarningAndOverride(t *testing.T) {
	legacyRoot := filepath.Join(t.TempDir(), "legacy")
	sharedRoot := filepath.Join(t.TempDir(), "one")
	for _, unified := range []bool{false, true} {
		var warning bytes.Buffer
		getenv := func(k string) string {
			if k == "PEER_ENVELOPE_ROOT" {
				return legacyRoot
			}
			if unified && k == "PEERROBOTS_DIR" {
				return sharedRoot
			}
			return ""
		}
		want := legacyRoot
		if unified {
			want = filepath.Join(sharedRoot, "envelopes")
		}
		if got := Legacy(getenv, "PEER_ENVELOPE_ROOT", "envelopes", &warning); got != want {
			t.Fatalf("legacy precedence: got %q want %q", got, want)
		}
		if !strings.Contains(warning.String(), "PEER_ENVELOPE_ROOT is deprecated") {
			t.Fatal("legacy warning missing")
		}
	}
}

func TestEventLogOverridePrecedence(t *testing.T) {
	sharedRoot := filepath.Join(t.TempDir(), "shared")
	legacyEvents := filepath.Join(t.TempDir(), "old-events")
	env := func(k string) string {
		switch k {
		case "PEERROBOTS_DIR":
			return sharedRoot
		case "PEERROBOTS_LOG_DIR":
			return legacyEvents
		}
		return ""
	}
	if got := EventLogDir(env); got != filepath.Join(sharedRoot, "events") {
		t.Fatalf("event override diverged from unified root: %q", got)
	}
}

func TestMkdirAllCreatesIgnoreOnce(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PEERROBOTS_DIR", root)
	if err := MkdirAll(filepath.Join(root, "registry"), 0o755); err != nil {
		t.Fatal(err)
	}
	ignore := filepath.Join(root, ".gitignore")
	content, err := os.ReadFile(ignore)
	if err != nil || string(content) != "*\n" {
		t.Fatalf("ignore content = %q, err=%v", content, err)
	}
	if err := os.WriteFile(ignore, []byte("keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := MkdirAll(filepath.Join(root, "blobs"), 0o755); err != nil {
		t.Fatal(err)
	}
	content, err = os.ReadFile(ignore)
	if err != nil || string(content) != "keep me\n" {
		t.Fatalf("pre-existing ignore changed to %q, err=%v", content, err)
	}
}

func TestEnsureWaitsForConcurrentIgnorePublisher(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PEERROBOTS_DIR", root)
	lock := filepath.Join(root, ignoreLockName)
	if err := os.Mkdir(lock, 0o700); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- Ensure() }()
	select {
	case err := <-done:
		t.Fatalf("Ensure returned before the ignore publisher finished: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Ensure did not continue after the ignore publisher finished")
	}
}

func TestWithinStateRootTreatsCrossVolumePathsAsExternal(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows volume semantics are required")
	}
	root := `C:\repo\.peerrobots`
	for _, target := range []string{
		`D:\peer-envelopes`,
		`\\server\share\peer-envelopes`,
	} {
		if _, err := filepath.Rel(root, target); err == nil {
			t.Errorf("test path %q unexpectedly shares the state root volume", target)
			continue
		}
		if withinStateRoot(root, target) {
			t.Errorf("cross-volume path %q was considered inside the state root", target)
		}
	}
}

func TestMkdirAllLegacyEnvelopeRootOnAnotherVolume(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows volume semantics are required")
	}

	work := t.TempDir()
	t.Chdir(work)
	activeRoot := filepath.Join(work, ".peerrobots")
	t.Setenv("PEERROBOTS_DIR", "")
	legacyVolume := "D:"
	if strings.EqualFold(filepath.VolumeName(work), legacyVolume) {
		legacyVolume = "C:"
	}
	t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(legacyVolume+string(filepath.Separator), "peer-envelopes"))
	legacyRoot := Legacy(os.Getenv, "PEER_ENVELOPE_ROOT", "envelopes", nil)
	target := filepath.Join(legacyRoot, "eng_test")

	originalRel, originalMkdirAll := stateRootRel, stateRootMkdirAll
	t.Cleanup(func() {
		stateRootRel, stateRootMkdirAll = originalRel, originalMkdirAll
	})
	stateRootRel = func(root, path string) (string, error) {
		if root != activeRoot || path != target {
			t.Fatalf("unexpected Rel arguments: root=%q path=%q", root, path)
		}
		return "", errors.New("different volumes")
	}
	created := filepath.Join(t.TempDir(), "legacy-envelope")
	stateRootMkdirAll = func(path string, perm os.FileMode) error {
		if path != target {
			t.Fatalf("MkdirAll path = %q, want legacy envelope path %q", path, target)
		}
		return os.MkdirAll(created, perm)
	}

	if err := MkdirAll(target, 0o755); err != nil {
		t.Fatalf("MkdirAll legacy envelope root: %v", err)
	}
	if info, err := os.Stat(created); err != nil || !info.IsDir() {
		t.Fatalf("legacy envelope root was not created: info=%v err=%v", info, err)
	}
	if _, err := os.Stat(filepath.Join(activeRoot, ".gitignore")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("external legacy root unexpectedly created active-root ignore: %v", err)
	}
}
