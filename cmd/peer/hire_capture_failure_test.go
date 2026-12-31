package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

type captureLockCommandLauncher struct {
	detachTestLauncher
	lockPath string
	lockErr  error
}

func (l *captureLockCommandLauncher) Invoke(_ context.Context, e *driver.Engagement, _ string) (*envelope.Envelope, error) {
	if e.Workdir == nil {
		return nil, os.ErrInvalid
	}
	response := "command capture-lock response"
	if err := os.WriteFile(filepath.Join(*e.Workdir, e.EngagementID+".result"), []byte(response), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(*e.Workdir, "deliverable.txt"), []byte("real lane output\n"), 0o644); err != nil {
		return nil, err
	}
	l.lockPath, l.lockErr = plantCommandStaleIndexLock(*e.Workdir)
	if l.lockErr != nil {
		return nil, l.lockErr
	}
	ref, err := blob.Write(os.Getenv("PEER_BLOB_ROOT"), []byte(response))
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    e.EngagementID,
		Turn:            e.Turn,
		Seat:            string(e.Seat),
		DriverTier:      string(l.Tier()),
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel(e.ModelRequested),
		Usage:           envelope.UnreportedUsage(),
		Response:        &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes},
		StartedAt:       now,
		EndedAt:         now,
	}, nil
}

func (l *captureLockCommandLauncher) Capture(context.Context, io.Reader, *driver.Engagement) (*envelope.Envelope, error) {
	return nil, nil
}

func plantCommandStaleIndexLock(workdir string) (string, error) {
	cmd := exec.Command("git", "rev-parse", "--git-path", "index.lock")
	cmd.Dir = workdir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	path := filepath.FromSlash(strings.TrimSpace(string(out)))
	if !filepath.IsAbs(path) {
		path = filepath.Join(workdir, path)
	}
	if err := os.WriteFile(path, []byte("stale command lock\n"), 0o644); err != nil {
		return "", err
	}
	staleAt := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path, staleAt, staleAt); err != nil {
		return "", err
	}
	return path, nil
}

func TestHireCommand_CaptureLockFailsVoice(t *testing.T) {
	h := newHireDetachHarness(t)
	t.Chdir(h.repoRoot)
	t.Setenv("PEER_HIRE_NO_BEAD", "1")
	t.Setenv("PEER_REGISTRY_ROOT", h.registryRoot)
	t.Setenv("PEER_BLOB_ROOT", h.blobRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", h.envelopeRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", h.logDir)

	launcher := &captureLockCommandLauncher{}
	oldResolve := resolveHireLauncher
	t.Cleanup(func() { resolveHireLauncher = oldResolve })
	resolveHireLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		if seat != "codex" {
			t.Fatalf("unexpected seat %q", seat)
		}
		return launcher, model, effort, nil
	}

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if code := runHire([]string{"codex", "capture lock fixture"}, stdout, stderr); code != exitProviderFailed {
		_ = stderr.Sync()
		t.Fatalf("peer hire exit = %d, want provider failure %d; stderr=%s", code, exitProviderFailed, readFile(t, stderr.Name()))
	}
	if launcher.lockErr != nil {
		t.Fatalf("plant stale index.lock: %v", launcher.lockErr)
	}
	if err := stderr.Sync(); err != nil {
		t.Fatalf("sync stderr: %v", err)
	}
	stderrText := readFile(t, stderr.Name())
	if !strings.Contains(stderrText, "peer: delegation dlg_") || !strings.Contains(stderrText, "seat=codex voices=1") {
		t.Fatalf("peer hire stderr has no delegation receipt line:\n%s", stderrText)
	}
	if !strings.Contains(stderrText, "Hire failed. The files weren't saved.") {
		t.Errorf("unclear failure: %s", stderrText)
	}
	var voiceLine string
	for _, line := range strings.Split(readFile(t, stderr.Name()), "\n") {
		if strings.Contains(line, "refused=false failed=true") {
			if voiceLine != "" {
				t.Fatalf("multiple hire voice lines: first=%q next=%q", voiceLine, line)
			}
			voiceLine = line
		}
	}
	if voiceLine == "" {
		t.Fatalf("peer hire stderr has no failed voice line:\n%s", readFile(t, stderr.Name()))
	}
	for _, want := range []string{
		"refused=false failed=true",
		"stale index.lock " + strings.Trim(strconv.Quote(launcher.lockPath), `"`),
		"predates agent start",
		"not removed",
	} {
		if !strings.Contains(voiceLine, want) {
			t.Fatalf("peer hire stderr %q does not contain %q", voiceLine, want)
		}
	}
	if err := stdout.Sync(); err != nil {
		t.Fatalf("sync stdout: %v", err)
	}
	stdoutText := readFile(t, stdout.Name())
	if !strings.Contains(stdoutText, "(uncaptured)") || !strings.Contains(stdoutText, "command capture-lock response") {
		t.Fatalf("peer hire stdout did not preserve the uncaptured response:\n%s", stdoutText)
	}
}
