package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentWorkflowBoundary(t *testing.T) {
	const rounds = 20
	proctest.Run(t, 3, nil, func(p *proctest.Process) {
		for i := range rounds {
			key := fmt.Sprint(i)
			entry := WorkflowPendingEntry{SessionID: "session", ToolUseID: key, EngagementID: "eng_" + key}
			p.Barrier()
			if p.Index != 0 {
				if err := enqueueWorkflowPending(p.Dir, entry); err == nil {
					if err := os.Mkdir(filepath.Join(p.Dir, "created-"+key), 0o700); err != nil {
						t.Fatal(err)
					}
				} else if !strings.Contains(err.Error(), "already exists") {
					t.Fatal(err)
				}
			}
			for deadline := time.Now().Add(3 * time.Second); ; {
				got, err := loadWorkflowPending(p.Dir, entry.SessionID, key)
				if err == nil && got == nil && p.Index == 0 && time.Now().Before(deadline) {
					continue
				}
				if err != nil || got == nil || *got != entry {
					t.Fatalf("initial boundary %s: %+v, %v", key, got, err)
				}
				break
			}
			p.Barrier()
			entry.RunID = fmt.Sprintf("wf_%d-%d", i, p.Index)
			entry.TaskID = entry.RunID
			if err := saveWorkflowPending(p.Dir, entry); err != nil {
				t.Fatal(err)
			}
			got, err := loadWorkflowPending(p.Dir, entry.SessionID, key)
			if err != nil || got == nil || got.RunID == "" || got.RunID != got.TaskID {
				t.Fatalf("enriched boundary %s: %+v, %v", key, got, err)
			}
			if won, err := claimWorkflowTerminus(p.Dir, entry); err != nil {
				t.Fatal(err)
			} else if won {
				if err := os.Mkdir(filepath.Join(p.Dir, "terminal-"+key), 0o700); err != nil {
					t.Fatal(err)
				}
			}
		}
	}, func(dir string) {
		entries, err := ListWorkflowPending(dir)
		if err != nil || len(entries) != rounds {
			t.Fatalf("%d boundaries: %v", len(entries), err)
		}
		for i := range rounds {
			for _, prefix := range []string{"created-", "terminal-"} {
				if _, err := os.Stat(filepath.Join(dir, prefix+fmt.Sprint(i))); err != nil {
					t.Fatal(err)
				}
			}
		}
	})
}

func TestConcurrentWorkflowSightings(t *testing.T) {
	const rounds = 24
	entry := WorkflowPendingEntry{SessionID: "session", ToolUseID: "tool", EngagementID: "eng_w", RunID: "wf_run"}
	payload := SubagentStopPayload{SessionID: entry.SessionID, AgentID: "child", AgentType: "worker", AgentTranscriptPath: "/workflows/wf_run/child.jsonl"}
	want := WorkflowInteriorSighting{AgentID: payload.AgentID, AgentType: payload.AgentType, AgentTranscriptPath: payload.AgentTranscriptPath}
	proctest.Run(t, 3, func(dir string) {
		for i := range rounds {
			if err := enqueueWorkflowPending(filepath.Join(dir, fmt.Sprint(i)), entry); err != nil {
				t.Fatal(err)
			}
		}
	}, func(p *proctest.Process) {
		for i := range rounds {
			root := filepath.Join(p.Dir, fmt.Sprint(i))
			p.Barrier()
			if p.Index != 0 {
				result, err := RecordWorkflowInteriorSighting(root, payload)
				if err != nil || !result.Matched || result.EngagementID != entry.EngagementID {
					t.Fatalf("record: %+v, %v", result, err)
				}
				if err := os.Mkdir(filepath.Join(root, fmt.Sprint(result.Duplicate)), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for deadline := time.Now().Add(3 * time.Second); ; {
				got, err := loadWorkflowInteriorSightings(root, entry)
				if err == nil && len(got) == 0 && p.Index == 0 && time.Now().Before(deadline) {
					continue
				}
				if err != nil || len(got) != 1 || got[0] != want {
					t.Fatalf("sighting %d: %+v, %v", i, got, err)
				}
				break
			}
		}
	}, nil)
}
