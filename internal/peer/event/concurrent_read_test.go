package event

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/jsonl"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentCommittedEvents(t *testing.T) {
	const writers, rounds = 3, 12
	scan := func(dir string) map[string]int {
		f, err := os.Open(filepath.Join(dir, StreamFile))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		seq := map[string]int{}
		_, err = jsonl.ForEachCommitted(f, func(line []byte) error {
			e, err := DecodeEventStrict(line)
			if err != nil {
				return err
			}
			seq[e.WriterID]++
			if e.WriterID == "" || e.SequenceNumber != seq[e.WriterID] {
				t.Fatalf("writer %q sequence %d, expected %d", e.WriterID, e.SequenceNumber, seq[e.WriterID])
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return seq
	}
	proctest.Run(t, writers, nil, func(p *proctest.Process) {
		w, err := NewWriter(p.Dir, "sess", "events")
		if err != nil {
			t.Fatal(err)
		}
		p.Barrier()
		for i := range rounds {
			event, err := w.Append("eng_evt", EngagementStarted, "orchestrator", "orchestrator", map[string]any{"verb": "ask", "seat": "codex", "driver_tier": "process", "fence": map[string]any{}, "brief_sha256": "0"})
			if err != nil {
				t.Fatal(err)
			}
			if scan(p.Dir)[event.WriterID] != i+1 {
				t.Fatalf("missing event %d", i+1)
			}
		}
	}, func(dir string) {
		seq := scan(dir)
		if len(seq) != writers {
			t.Fatalf("writers: %v", seq)
		}
		for id, n := range seq {
			if n != rounds {
				t.Errorf("%s: %d records", id, n)
			}
		}
	})
}
