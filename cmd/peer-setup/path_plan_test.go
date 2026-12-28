package main

import (
	"github.com/peerrobots/peerrobots/internal/peer/setup"
	"os"
	"strings"
	"testing"
)

func TestPlanPrintsAbsoluteCommandAndAgyDisclosure(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "plan")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	pl := setup.Plan{PeerCommand: "/opt/peer/bin/peer", PeerCommandSource: "peer-setup executable sibling", Detection: setup.Detection{Hosts: []setup.HostDetection{{ID: "agy", Notes: []string{"installed agy differs from measured 1.3.0; honor claims only; use PEER_AGY_BIN"}}}}}
	printPlan(f, pl, "")
	raw, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{pl.PeerCommand, pl.PeerCommandSource, pl.Detection.Hosts[0].Notes[0]} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("plan omitted executable/disclosure %q: %s", want, raw)
		}
	}
}
