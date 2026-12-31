package harness

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentAgentBinding(t *testing.T) {
	const rounds = 24
	proctest.Run(t, 3, func(dir string) {
		for i := range rounds {
			session := fmt.Sprint(i)
			if err := enqueuePending(filepath.Join(dir, "pending"), session, PendingEntry{EngagementID: "eng_only", SubagentType: "nester"}); err != nil {
				t.Fatal(err)
			}
		}
	}, func(p *proctest.Process) {
		bind, pending := filepath.Join(p.Dir, "agents"), filepath.Join(p.Dir, "pending")
		for i := range rounds {
			session := fmt.Sprint(i)
			p.Barrier()
			got, diag, err := resolveAgentBinding(bind, pending, session, "parent", "nester")
			if err != nil || diag != "" || got != "eng_only" {
				t.Fatalf("session %s resolved to %q, want eng_only: %s %v", session, got, diag, err)
			}
			if again, err := Lookup(bind, session, "parent"); err != nil || again != got {
				t.Fatalf("session %s stored %q: %v", session, again, err)
			}
			if won, err := claimEngagement(bind, session, got); err != nil || won {
				t.Fatalf("claim not retained for %q: %v", got, err)
			}
		}
	}, nil)
}

func TestConcurrentAgentClaims(t *testing.T) {
	const workers, rounds = 3, 12
	proctest.Run(t, workers, nil, func(p *proctest.Process) {
		bind, pending := filepath.Join(p.Dir, "agents"), filepath.Join(p.Dir, "pending")
		for i := range rounds {
			session := fmt.Sprint(i)
			entry := PendingEntry{EngagementID: fmt.Sprintf("eng_%d", p.Index), SubagentType: "worker"}
			if err := enqueuePending(pending, session, entry); err != nil {
				t.Fatal(err)
			}
			p.Barrier()
			resolve := func(agent string) {
				t.Helper()
				got, diag, err := resolveAgentBinding(bind, pending, session, agent, "worker")
				if err != nil || got == "" || diag != "" {
					t.Fatalf("agent %s got %q, %s, %v", agent, got, diag, err)
				}
				if id, err := Lookup(bind, session, agent); err != nil || id != got {
					t.Fatalf("agent %s looked up %q, want %q, %v", agent, id, got, err)
				}
			}
			resolve("shared")
			p.Barrier()
			if p.Index != 0 {
				resolve(fmt.Sprint(p.Index))
			}
		}
	}, func(dir string) {
		bind := filepath.Join(dir, "agents")
		for i := range rounds {
			session := fmt.Sprint(i)
			bound, err := boundEngagementIDs(bind, session)
			if err != nil || len(bound) != workers {
				t.Fatalf("session %s: %v, %v", session, bound, err)
			}
			data, err := os.ReadFile(agentBindPath(bind, session))
			if err != nil || bytes.Count(data, []byte{'\n'}) != workers {
				t.Fatalf("session %s: expected one stored binding per agent, got %s: %v", session, data, err)
			}
		}
	})
}
