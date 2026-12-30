package stateroot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentStateRoot(t *testing.T) {
	proctest.Run(t, 3, nil, func(p *proctest.Process) {
		for i := range 24 {
			root := filepath.Join(p.Dir, fmt.Sprint(i))
			t.Setenv("PEERROBOTS_DIR", root)
			p.Barrier()
			if p.Index != 0 {
				if err := Ensure(); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(root, ".gitignore")
			for deadline := time.Now().Add(30 * time.Second); ; {
				data, err := fsutil.ReadFile(path)
				if p.Index == 0 && errors.Is(err, os.ErrNotExist) && time.Now().Before(deadline) {
					continue
				}
				if err != nil || string(data) != "*\n" {
					t.Fatalf("root %d: ignore %q: %v", i, data, err)
				}
				break
			}
		}
	}, nil)
}

func TestEnsureAfterAKillAtEachStep(t *testing.T) {
	now := time.Now()
	type file struct {
		text string
		age  time.Duration
	}
	for name, tc := range map[string]struct {
		lock  time.Duration
		files map[string]file
		want  string
	}{
		"only the folder":                          {want: "*\n"},
		"an empty temporary file":                  {files: map[string]file{".tmp.X": {}}, want: "*\n"},
		"a whole temporary file":                   {files: map[string]file{".tmp.X": {text: "*\n"}}, want: "*\n"},
		"the rule and its temporary file":          {files: map[string]file{".tmp.X": {text: "*\n"}, ".gitignore": {text: "*\n"}}, want: "*\n"},
		"v1.0.0 holds its lock":                    {lock: time.Millisecond, want: "*\n"},
		"a v1.0.0 lock from last month":            {lock: 720 * time.Hour, want: "*\n"},
		"v1.0.0 has not written the rule yet":      {lock: 2 * time.Second, files: map[string]file{".gitignore": {age: time.Second}}, want: "*\n"},
		"v1.0.0 was killed before the rule":        {lock: 720 * time.Hour, files: map[string]file{".gitignore": {age: 720*time.Hour - time.Second}}, want: "*\n"},
		"v1.0.0 was killed after the rule":         {lock: time.Hour, files: map[string]file{".gitignore": {text: "*\n", age: time.Hour}}, want: "*\n"},
		"the user's rules beside a lock":           {lock: time.Hour, files: map[string]file{".gitignore": {text: "mine\n", age: time.Hour}}, want: "mine\n"},
		"the user's empty file":                    {files: map[string]file{".gitignore": {}}},
		"the user's empty file beside an old lock": {lock: 720 * time.Hour, files: map[string]file{".gitignore": {}}},
		"the user's older empty file and a lock":   {lock: time.Hour, files: map[string]file{".gitignore": {age: 2 * time.Hour}}},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("PEERROBOTS_DIR", root)
			lock := filepath.Join(root, ignoreLockName)
			if tc.lock != 0 {
				if err := errors.Join(os.Mkdir(lock, 0o700), os.Chtimes(lock, now, now.Add(-tc.lock))); err != nil {
					t.Fatal(err)
				}
			}
			for name, f := range tc.files {
				path := filepath.Join(root, name)
				if err := errors.Join(os.WriteFile(path, []byte(f.text), 0o600), os.Chtimes(path, now, now.Add(-f.age))); err != nil {
					t.Fatal(err)
				}
			}
			started := time.Now()
			if err := MkdirAll(filepath.Join(root, "registry"), 0o700); err != nil {
				t.Fatal(err)
			}
			if waited := time.Since(started); waited > 4*time.Second {
				t.Errorf("waited %s", waited)
			}
			if got, err := os.ReadFile(filepath.Join(root, ".gitignore")); err != nil || string(got) != tc.want {
				t.Errorf("ignore %q: %v, want %q", got, err, tc.want)
			}
			if _, err := os.Lstat(lock); (err == nil) != (tc.lock != 0) {
				t.Errorf("another peer's lock was touched: %v", err)
			}
		})
	}
}

func TestIgnoreRuleWithoutHardLinks(t *testing.T) {
	writeNewFile = func(string, []byte, os.FileMode) error { return errors.ErrUnsupported }
	t.Cleanup(func() { writeNewFile = fsutil.WriteNewFile })
	root := t.TempDir()
	t.Setenv("PEERROBOTS_DIR", root)
	for range 2 {
		if err := Ensure(); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.ReadFile(filepath.Join(root, ".gitignore")); err != nil || string(got) != "*\n" {
		t.Fatalf("ignore %q: %v", got, err)
	}
}

func TestNothingIsCreatedWithoutTheIgnoreRule(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PEERROBOTS_DIR", root)
	writeNewFile = func(path string, _ []byte, _ os.FileMode) error {
		return errors.Join(errors.New("no space left"), os.Remove(root))
	}
	t.Cleanup(func() { writeNewFile = fsutil.WriteNewFile })
	records := filepath.Join(root, "registry")
	if err := MkdirAll(records, 0o700); err == nil {
		t.Fatal("no error")
	}
	if _, err := os.Lstat(records); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a record folder exists without the ignore rule: %v", err)
	}
}
