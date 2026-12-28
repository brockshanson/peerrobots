// Package agyfreeze implements the "braces" layer of a three-layer agy
// version freeze (belt: AGY_CLI_DISABLE_AUTO_UPDATE=1 in the child env;
// braces: this package; proof: sha256 attestation before/after every exec,
// done by the caller against the Pin this package returns).
//
// A bare private copy is NOT a freeze: agy's self-updater rewrites whatever
// file it considers its own running executable in place, including a
// relocated copy on a private tmp path, even with the updater's own disable
// switch set. The updater's observed write shape is atomic rename-over (a
// fakebin renamed over the target, mirroring the real `.old`-backup swap)
// plus, separately, direct truncate-write and unlink.
//
// chmod on the file alone does not stop the rename-over case: rename(2) only
// requires write permission on the containing directory. Darwin uses the BSD
// immutable flag (`chflags uchg`); elsewhere the portable fallback makes BOTH
// the program and its private staging directory 0555.
//
// This package therefore does four things: Stage (copy the source binary to
// a fresh private directory), SHA256File (hash a file), Freeze/Unfreeze (the
// platform-specific immutable-flag or read-only toggle — see freeze_darwin.go
// and freeze_other.go), and Teardown (unfreeze + remove, so the freeze does not
// leave an orphaned undeletable file behind). StageAndFreeze and Pin.Verify
// compose these into a stage -> sha-verify -> freeze flow.
package agyfreeze

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ErrUnsupportedPlatform is retained for callers that classify older
// agyfreeze errors. Current implementations use darwin's immutable flag or
// the portable read-only-copy fallback, so neither shipped Freeze path emits
// it.
var ErrUnsupportedPlatform = errors.New("agyfreeze: immutable-flag freeze/unfreeze is not implemented on this platform")

const (
	ownerPIDFile      = OwnerFile
	unownedStaleAfter = 24 * time.Hour
)

// ErrSHAMismatch is returned by StageAndFreeze when the staged copy's sha256
// does not match the caller-supplied wantSHA. The failed staging directory is
// removed before the error returns, so a refused pin cannot accumulate under
// the host temporary directory.
var ErrSHAMismatch = errors.New("agyfreeze: staged copy sha256 does not match the expected pin")

// ErrFreezeRace is returned by StageAndFreeze when the staged copy's sha256
// AFTER Freeze succeeds no longer matches its sha256 from immediately before
// Freeze was called. Freeze itself only stops writes from the moment it
// takes effect — there is an unavoidable window between "the copy is fully
// written" and "the immutable flag is applied" during which something else
// (in the threat model this package exists for: agy's own self-updater,
// which rewrites whatever file it considers its own running executable)
// could have mutated the file first. Re-hashing after
// Freeze and comparing to the pre-freeze digest is what turns "we assumed
// nothing raced us into that window" into a checked fact rather than an
// assumption — this applies even when the caller passes no wantSHA to
// StageAndFreeze (i.e. no external pin to check against): the copy is still
// compared against ITSELF, before vs. after the freeze call.
var ErrFreezeRace = errors.New("agyfreeze: staged copy changed between staging and Freeze taking effect")

// OwnerFile is the marker StageAndFreeze and StageTreeAndFreeze add beside the
// copied files, so a TreePin always lists one file the source does not have.
const OwnerFile = "peer-owner.pid"

// Pin is a staged, sha-attested, (usually) frozen copy of a binary.
type Pin struct {
	// Path is the absolute path to the staged copy. Every exec must use
	// this path directly — never a bare command name resolved via PATH,
	// because a bare name resolves against the calling process's PATH
	// before any env override is consulted.
	Path string
	// SHA is sha256(Path) hex-encoded, recorded immediately after Stage copies
	// the program and confirmed unchanged after Freeze succeeds.
	SHA string
}

// Stage copies srcPath into a freshly created temporary directory (under the
// default temp dir — $TMPDIR on darwin/linux) named by dirPattern (passed to
// os.MkdirTemp's pattern argument; "" is fine), and returns the absolute
// destination path. The copy is written 0o755 and is NOT frozen — call
// Freeze (or use StageAndFreeze) once staging is verified. A failed stage
// removes its private directory before returning.
func Stage(srcPath, dirPattern string) (dstPath string, err error) {
	blob, err := os.ReadFile(srcPath)
	if err != nil {
		return "", fmt.Errorf("agyfreeze: read source binary at %s: %w", srcPath, err)
	}
	dir, err := os.MkdirTemp("", dirPattern)
	if err != nil {
		return "", fmt.Errorf("agyfreeze: create staging dir: %w", err)
	}
	defer func() {
		if err == nil {
			return
		}
		if removeErr := removeStagingDir(dir); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("agyfreeze: remove failed staging dir %s: %w", dir, removeErr))
		}
	}()
	if err := os.WriteFile(filepath.Join(dir, ownerPIDFile), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return "", fmt.Errorf("agyfreeze: mark staging owner: %w", err)
	}
	dstPath = filepath.Join(dir, filepath.Base(srcPath))
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return "", fmt.Errorf("agyfreeze: create staged copy: %w", err)
	}
	if _, err := f.Write(blob); err != nil {
		_ = f.Close()
		return "", fmt.Errorf("agyfreeze: write staged copy: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("agyfreeze: close staged copy: %w", err)
	}
	return dstPath, nil
}

// SweepStale removes abandoned staging directories with prefix. It never
// removes a live owner's copy; an unowned copy is retained for one day so a
// crashed run can still be inspected. Cleanup is best-effort by design.
func SweepStale(tempDir, prefix string, alive func(pid int) bool) {
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		dir := filepath.Join(tempDir, entry.Name())
		if blob, err := os.ReadFile(filepath.Join(dir, ownerPIDFile)); err == nil {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(blob)))
			if parseErr == nil && pid > 0 {
				if pid != os.Getpid() && (alive == nil || !alive(pid)) {
					removeStagedDir(dir)
				}
				continue
			}
			// An empty file can belong to a run starting now, so judge it by age.
		}
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > unownedStaleAfter {
			removeStagedDir(dir)
		}
	}
}

func removeStagedDir(dir string) {
	_ = TeardownTree(TreePin{Root: dir})
}

func removeStagingDir(dir string) error {
	err := os.RemoveAll(dir)
	if err == nil || runtime.GOOS != "windows" {
		return err
	}
	deadline := time.Now().Add(250 * time.Millisecond)
	for err != nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		err = os.RemoveAll(dir)
	}
	return err
}

// SHA256File hashes the file at path and returns the hex digest.
func SHA256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("agyfreeze: open %s for hashing: %w", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("agyfreeze: hash %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// StageAndFreeze stages srcPath, verifies its digest against wantSHA (skip
// the check by passing ""), and — only on a match — freezes it immediately,
// before returning. The "stage -> sha-verify -> freeze" order is
// load-bearing: freezing must happen before the first exec, and
// verification must happen before freezing so a corrupted or substituted
// binary is never pinned.
//
// After Freeze succeeds, the copy is re-hashed and compared against its own
// pre-freeze digest (shaMatchesPreFreeze), independent of whether wantSHA
// was supplied at all — this closes the copy-to-freeze race window: Freeze
// only stops writes from the instant it takes effect, so anything that
// wrote to the copy between Stage finishing and Freeze applying (the
// self-updater is exactly the threat this guards against) would otherwise
// go unnoticed even though the file is frozen from that point on. A
// mismatch here returns ErrFreezeRace after teardown. A caller that received
// an error has no usable Pin and therefore must not have to recover a frozen
// private copy it cannot address.
func StageAndFreeze(srcPath, dirPattern, wantSHA string) (pin Pin, err error) {
	dst, err := Stage(srcPath, dirPattern)
	if err != nil {
		return Pin{}, err
	}
	cleanup := true
	defer func() {
		if !cleanup {
			return
		}
		if teardownErr := Teardown(Pin{Path: dst}); teardownErr != nil && err != nil {
			err = errors.Join(err, teardownErr)
		}
	}()
	preSHA, err := SHA256File(dst)
	if err != nil {
		return Pin{}, err
	}
	if wantSHA != "" && preSHA != wantSHA {
		return Pin{}, fmt.Errorf("%w: staged %s sha256=%s, want %s", ErrSHAMismatch, dst, preSHA, wantSHA)
	}
	if afterStageHook != nil {
		afterStageHook(dst)
	}
	if err := Freeze(dst); err != nil {
		return Pin{}, fmt.Errorf("agyfreeze: freeze staged copy %s: %w", dst, err)
	}
	postSHA, err := SHA256File(dst)
	if err != nil {
		return Pin{}, fmt.Errorf("agyfreeze: re-hash %s after Freeze: %w", dst, err)
	}
	if !shaMatchesPreFreeze(preSHA, postSHA) {
		return Pin{}, fmt.Errorf("%w: %s pre-freeze sha256=%s, post-freeze sha256=%s", ErrFreezeRace, dst, preSHA, postSHA)
	}
	pin = Pin{Path: dst, SHA: preSHA}
	cleanup = false
	return pin, nil
}

var afterStageHook func(stagedPath string)

func shaMatchesPreFreeze(preSHA, postSHA string) bool {
	return preSHA == postSHA
}

// Verify re-hashes p.Path and reports whether it still matches p.SHA. A
// mismatch means the frozen copy changed somewhere this caller cannot see
// into — the proof layer firing.
func (p Pin) Verify() (ok bool, actual string, err error) {
	actual, err = SHA256File(p.Path)
	if err != nil {
		return false, "", err
	}
	return actual == p.SHA, actual, nil
}

// Teardown unfreezes p.Path (a no-op error-wise if it was never frozen) and
// removes its containing directory. Call this exactly once, after every exec
// that needed the freeze is done — an unfrozen file is, once again, subject
// to the rename-over/truncate/unlink writes this package exists to block.
func Teardown(p Pin) error {
	if p.Path == "" {
		return nil
	}
	if err := Unfreeze(p.Path); err != nil && !errors.Is(err, ErrUnsupportedPlatform) {
		return fmt.Errorf("agyfreeze: unfreeze %s before teardown: %w", p.Path, err)
	}
	dir := filepath.Dir(p.Path)
	if err := removeStagingDir(dir); err != nil {
		return fmt.Errorf("agyfreeze: remove staging dir %s: %w", dir, err)
	}
	return nil
}
