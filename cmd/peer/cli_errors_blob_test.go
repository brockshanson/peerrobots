package main

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

func TestCLIErrorNamesMissingBlob(t *testing.T) {
	t.Setenv("PEER_DEBUG", "")
	cause := &os.PathError{Op: "openat", Path: "/old/state/blobs/sha256/x.raw", Err: os.ErrNotExist}
	err := fmt.Errorf("read: %w", &resultread.BlobMissingError{Digest: strings.Repeat("a", 64), Cause: cause})
	got := cliErrorMessage("result page unavailable", err)
	if !strings.Contains(got, "blob not found under state root") || strings.Contains(got, "/old/state") {
		t.Fatalf("got %q", got)
	}
	t.Setenv("PEER_DEBUG", "1")
	if got := cliErrorMessage("result page unavailable", err); !strings.Contains(got, "/old/state") {
		t.Fatalf("debug mode should carry the cause, got %q", got)
	}
}
