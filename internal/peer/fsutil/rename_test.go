package fsutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestRenameReplace_ConcurrentWritersAllLand(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "row.json")
	const n = 32
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tmp := filepath.Join(dir, fmt.Sprintf("row.json.tmp.%d", i))
			if err := os.WriteFile(tmp, []byte(fmt.Sprintf("writer %d\n", i)), 0o644); err != nil {
				errs[i] = err
				return
			}
			errs[i] = RenameReplace(tmp, target)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("writer %d: %v", i, err)
		}
	}
	got, err := os.ReadFile(target)
	if err != nil || !strings.HasPrefix(string(got), "writer ") {
		t.Fatalf("target = %q, %v; want one writer's whole content", got, err)
	}
}

func TestRenameReplace_LongPath(t *testing.T) {
	dir := t.TempDir()
	deep := dir
	for len(deep) < 300 {
		deep = filepath.Join(deep, strings.Repeat("d", 40))
	}
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	tmp, target := filepath.Join(deep, "a.tmp"), filepath.Join(deep, "a.json")
	if err := os.WriteFile(tmp, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RenameReplace(tmp, target); err != nil {
		t.Fatalf("RenameReplace over MAX_PATH: %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
}

func TestRenameReplace_MissingSourceFailsFast(t *testing.T) {
	dir := t.TempDir()
	err := RenameReplace(filepath.Join(dir, "absent"), filepath.Join(dir, "target"))
	var le *os.LinkError
	if err == nil || !errors.As(err, &le) {
		t.Fatalf("err = %v, want *os.LinkError", err)
	}
}

func TestRenameReplace_OverAnOpenReader(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(target, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenShared(target)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	tmp := filepath.Join(dir, "events.jsonl.tmp")
	if err := os.WriteFile(tmp, []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RenameReplace(tmp, target); err != nil {
		t.Fatalf("replace under an OpenShared reader: %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "new\n" {
		t.Fatalf("target = %q, want the new content", got)
	}
}

func TestOpenShared_MissingIsNotExist(t *testing.T) {
	_, err := OpenShared(filepath.Join(t.TempDir(), "absent"))
	if !os.IsNotExist(err) {
		t.Fatalf("err = %v, want not-exist", err)
	}
}
