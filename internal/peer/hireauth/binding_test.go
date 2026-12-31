package hireauth

import (
	"context"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestABindingRefusesARowOutsideItsHire(t *testing.T) {
	cfg, x, _ := runtimeFixture(t)
	r, err := Prepare(context.Background(), cfg, x)
	if err != nil {
		t.Fatal(err)
	}
	const id, beadID = "eng_member", "fixture-1"
	b := &Binding{runtime: r, beadID: beadID, family: map[string]registry.MCPAdmission{}}
	held := beadID
	for name, row := range map[string]*registry.Row{
		"no admission": {EngagementID: id, Verb: "hire", BeadID: &held},
		"an ask":       {EngagementID: id, Verb: "ask", BeadID: &held},
	} {
		if err := b.Validate(context.Background(), row); !IsRefusal(err) {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
}
