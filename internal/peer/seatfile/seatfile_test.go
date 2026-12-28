//go:build !windows

package seatfile

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestReadRefusesEverythingButTheSeatsOwnFile(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, plant := range map[string]func(root string) error{
		"symlink": func(r string) error { return os.Symlink(secret, filepath.Join(r, "secret")) },
		"inside link": func(r string) error {
			return errors.Join(os.WriteFile(filepath.Join(r, "x"), nil, 0o600), os.Symlink("x", filepath.Join(r, "secret")))
		},
		"hard link": func(r string) error { return os.Link(secret, filepath.Join(r, "secret")) },
		"pipe":      func(r string) error { return syscall.Mkfifo(filepath.Join(r, "secret"), 0o600) },
		"folder":    func(r string) error { return os.Mkdir(filepath.Join(r, "secret"), 0o700) },
		"over the size": func(r string) error {
			return errors.Join(os.WriteFile(filepath.Join(r, "secret"), nil, 0o600), os.Truncate(filepath.Join(r, "secret"), MaxBytes+1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := plant(root); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { _, err := Read(root, "secret"); done <- err }()
			select {
			case err := <-done:
				if err == nil || errors.Is(err, os.ErrNotExist) {
					t.Fatalf("Read = %v, want a refusal", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Read hung")
			}
		})
	}
	root := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "dir")); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(root, filepath.Join("dir", "secret")); err == nil {
		t.Fatal("Read followed a linked folder")
	}
	if err := MkdirAll(root, filepath.Join("dir", "made"), 0o700); err == nil {
		t.Fatal("MkdirAll followed a linked folder")
	}
	if err := WriteNew(root, filepath.Join("dir", "new"), nil, 0o600); err == nil {
		t.Fatal("WriteNew followed a linked folder")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Fatalf("something was created outside: %v", entries)
	}
	if _, err := Read(root, "absent"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("absent file: %v", err)
	}
	if err := MkdirAll(root, filepath.Join("a", "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteNew(root, filepath.Join("a", "b", "f"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Read(root, filepath.Join("a", "b", "f")); err != nil || string(got) != "mine" {
		t.Fatalf("own file = %q, %v", got, err)
	}
}
