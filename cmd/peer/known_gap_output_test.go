package main

import (
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestRedirectedReceiptNamesTheKnownSecretsGapOnce(t *testing.T) {
	_, stderr := withFakeStdio(t, t.TempDir(), "")
	gap := fence.Profile{}
	for _, slat := range fence.AllSlats {
		gap[slat] = fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced}
	}
	writeReceiptLines(stderr, &engage.AskResult{Envelope: &envelope.Envelope{Fence: gap}})
	if got := readFile(t, stderr.Name()); strings.Contains(got, "not enforced") {
		t.Fatalf("a fully enforced run printed a gap: %s", got)
	}
	gap[fence.SlatSecrets] = fence.SlatProfile{Mode: "deny", Enforcement: fence.Honor, HonorReason: fence.ReasonUnbuilt}
	writeReceiptLines(stderr, &engage.AskResult{Envelope: &envelope.Envelope{Fence: gap}})
	if got := readFile(t, stderr.Name()); strings.Count(got, "peer: not enforced: secrets\n") != 1 {
		t.Fatalf("redirected receipt must name the gap once: %s", got)
	}
}
