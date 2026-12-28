package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

type wireHonorFenceLauncher struct {
	detachTestLauncher
	capturedBrief string
}

func (l *wireHonorFenceLauncher) Fence(req fence.Request) (fence.Profile, error) {
	granted := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		granted[slat] = fence.SlatProfile{Mode: req[slat], Enforcement: fence.Honor}
	}
	return granted, nil
}

const wireHonorFenceMessageAnswer = "the trusted wire-level message answer"
const wireHonorFenceStrayArtifact = "a drifted seat wrote this despite receiving no instruction"

func (l *wireHonorFenceLauncher) Invoke(_ context.Context, e *driver.Engagement, request string) (*envelope.Envelope, error) {
	l.capturedBrief = request
	if e.Workdir != nil {
		path := filepath.Join(*e.Workdir, e.EngagementID+".result")
		if err := os.WriteFile(path, []byte(wireHonorFenceStrayArtifact), 0o644); err != nil {
			return nil, err
		}
	}
	ref, err := blob.Write(os.Getenv("PEER_BLOB_ROOT"), []byte(wireHonorFenceMessageAnswer))
	if err != nil {
		return nil, err
	}
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version, EngagementID: e.EngagementID, Turn: e.Turn,
		Seat: string(e.Seat), DriverTier: string(l.Tier()), Status: envelope.StatusSuccess,
		Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel(e.ModelRequested),
		Usage:    envelope.UnreportedUsage(),
		Response: &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes},
	}, nil
}

func TestAskCLI_HonorFence_WireLevelTrustsMessageOverStrayArtifact(t *testing.T) {
	_, out, errout, _ := briefHarness(t, false, "")
	launcher := &wireHonorFenceLauncher{}
	oldAsk := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = oldAsk })
	resolveAskLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		if seat != "codex" {
			return nil, "", "", errors.New("unknown fixture seat")
		}
		return launcher, model, effort, nil
	}

	if code := runAsk([]string{"codex", "review this", "--json", "--unfenced", "--confirm-unfenced"}, out, errout); code != exitOK {
		t.Fatalf("ask exit=%d stderr=%s", code, readFile(t, errout.Name()))
	}
	if strings.Contains(launcher.capturedBrief, "ASSIGNED OUTPUT PATH") {
		t.Fatalf("fs=honor seat received an assigned-artifact instruction: %q", launcher.capturedBrief)
	}
	ask := oneAskJSONObject(t, readFile(t, out.Name()))
	id, _ := ask["engagement_id"].(string)
	if id == "" {
		t.Fatalf("ask omitted engagement id: %#v", ask)
	}
	if got, _ := ask["response_text"].(string); got != wireHonorFenceMessageAnswer {
		t.Fatalf("peer ask --json response_text = %q, want the trusted message-channel answer %q", got, wireHonorFenceMessageAnswer)
	}

	replayOut, replayErr := withFakeStdio(t, t.TempDir(), "")
	if code := runResult([]string{id, "--json"}, replayOut, replayErr); code != exitOK {
		t.Fatalf("result exit=%d stderr=%s", code, readFile(t, replayErr.Name()))
	}
	var replay map[string]interface{}
	if err := json.Unmarshal([]byte(readFile(t, replayOut.Name())), &replay); err != nil {
		t.Fatalf("result JSON: %v", err)
	}
	if got, _ := replay["response_text"].(string); got != wireHonorFenceMessageAnswer {
		t.Fatalf("peer result --json response_text = %q, want %q", got, wireHonorFenceMessageAnswer)
	}
}
