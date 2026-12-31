package status

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

var parentsNow = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) *string { return strPtr(parentsNow.Add(-d).Format(time.RFC3339)) }

func copyRow(parent, id string, state registry.State) *registry.Row {
	row := baseRow(id, state)
	row.ParentEngagementID, row.CreatedAt = &parent, *ago(48 * time.Hour)
	return row
}

func hireRow(state registry.State, voices ...string) *registry.Row {
	row := baseRow("eng_hire", state)
	row.FenceBasis, row.CreatedAt = fence.BasisNoInvocation, *ago(48 * time.Hour)
	row.Voices, row.VoiceEngagementIDs = len(voices), voices
	return row
}

func deadLease(t *testing.T, root, id string) {
	t.Helper()
	writeLease(t, root, id, &supervisor.Lease{LeaseSchemaVersion: supervisor.LeaseSchemaVersion, EngagementID: id, Pid: 4242, Host: "here",
		ClockSource: "wall", RenewedAt: *ago(2 * time.Hour), LeaseExpiresAt: *ago(time.Hour), LeaseTTLSeconds: 300})
}

func parentOptions(root string, alive bool) Options {
	return Options{RegistryRoot: root, LogDir: filepath.Join(root, "missing"), EnvelopeRoot: filepath.Join(root, "envelopes"), Host: "here",
		Now: func() time.Time { return parentsNow }, Probe: func(int) bool { return alive }}
}

func TestAParentFinishesWithItsLastCopy(t *testing.T) {
	root := t.TempDir()
	early, late, old := copyRow("eng_hire", "eng_early", registry.StateIdle), copyRow("eng_hire", "eng_late", registry.StateIdle), baseRow("eng_old", registry.StateIdle)
	early.LastTurnAt, late.LastTurnAt, old.LastTurnAt = ago(3*time.Hour), ago(time.Minute), ago(2*time.Hour)
	for _, row := range []*registry.Row{hireRow(registry.StateIdle, "eng_early", "eng_late"), early, late, old} {
		writeRow(t, root, row)
	}
	opts := parentOptions(root, false)
	opts.FinishedSince = parentsNow.Add(-time.Hour)
	report, err := Query(opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range report.Snapshots {
		if s.EngagementID == "eng_hire" {
			if want := parentsNow.Add(-time.Minute); !s.FinishedAt.Equal(want) {
				t.Fatalf("the hire finished at %v, want %v", s.FinishedAt, want)
			}
			return
		}
	}
	t.Fatal("a hire that finished a minute ago is hidden")
}

func TestACancelledFollowUpFinishesWhenItWasCancelled(t *testing.T) {
	for reason, want := range map[string]time.Duration{"cancelled": time.Minute, "lost the hire": 3 * time.Hour} {
		root := t.TempDir()
		row := baseRow("eng_one", registry.StateRetired)
		row.LastTurnAt, row.RetiredAt, row.RetireReason = ago(3*time.Hour), ago(time.Minute), &reason
		writeRow(t, root, row)
		opts := parentOptions(root, false)
		opts.EngagementID = "eng_one"
		report, err := Query(opts)
		if err != nil {
			t.Fatal(err)
		}
		if got := report.Snapshots[0].FinishedAt; !got.Equal(parentsNow.Add(-want)) {
			t.Errorf("%s: finished at %v, want %v ago", reason, got, want)
		}
	}
}

func TestAParentIsLostOnlyWhenNoCopyCanStillFinish(t *testing.T) {
	for name, c := range map[string]struct {
		alive, live, unwritten, claimed bool
		want                            supervisor.LeaseState
	}{
		"every open copy died":      {want: supervisor.StateAbandoned},
		"the copy's process lives":  {alive: true, want: supervisor.StateUnknownLiveness},
		"another copy has no lease": {live: true, want: supervisor.StateUnknownLiveness},
		"a copy has not started":    {unwritten: true, want: supervisor.StateUnknownLiveness},
		"a winner is being picked":  {claimed: true, want: supervisor.StateUnknownLiveness},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			parent, second := hireRow(registry.StateInvoking, "eng_dead", "eng_two"), registry.StateIdle
			if c.live {
				second = registry.StateInvoking
			}
			if c.claimed {
				parent.GateClaimedBy = strPtr("eng_two")
			}
			writeRow(t, root, parent)
			writeRow(t, root, copyRow("eng_hire", "eng_dead", registry.StateInvoking))
			if !c.unwritten {
				writeRow(t, root, copyRow("eng_hire", "eng_two", second))
			}
			deadLease(t, root, "eng_dead")
			opts := parentOptions(root, c.alive)
			opts.EngagementID, opts.IncludeTerminal = "eng_hire", true
			ready, err := WaitReadiness(opts)
			if err != nil {
				t.Fatal(err)
			}
			report, err := Query(opts)
			if err != nil {
				t.Fatal(err)
			}
			if got := report.Snapshots[0].LeaseState; ready.LeaseState != c.want || got != c.want {
				t.Fatalf("wait sees %s and status %s, want %s", ready.LeaseState, got, c.want)
			}
		})
	}
}

func TestAHireWhoseCopiesFailedOrWereCancelledSaysSo(t *testing.T) {
	root := t.TempDir()
	for _, row := range []*registry.Row{hireRow(registry.StateInvoking, "eng_a", "eng_b"), copyRow("eng_hire", "eng_a", registry.StateError), copyRow("eng_hire", "eng_b", registry.StateRetired)} {
		writeRow(t, root, row)
	}
	if _, err := registry.Update(root, "eng_hire", func(row *registry.Row) error { row.State = registry.StateError; return nil }); err != nil {
		t.Fatal(err)
	}
	opts := parentOptions(root, false)
	opts.EngagementID = "eng_hire"
	report, err := Query(opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := report.Snapshots[0].FailureReason; got != "every copy failed" {
		t.Fatalf("failure reason = %q", got)
	}
}
