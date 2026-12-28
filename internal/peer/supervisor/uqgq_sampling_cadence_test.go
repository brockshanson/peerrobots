package supervisor

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

func TestUQGQSamplingCadenceStaysBoundedDuringIdleRun(t *testing.T) {
	const (
		maxSampleGap = 8 * time.Minute
		idleRun      = 3 * time.Hour
	)

	logDir := t.TempDir()
	w, err := pevent.NewWriter(logDir, "sess", "run")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}

	now := time.Date(2026, time.December, 13, 12, 0, 0, 0, time.UTC)
	stopObserver := w.SetEffectObserver("eng_uqgq", func() interface{} {
		return map[string]interface{}{"observed_at": now.Format(time.RFC3339)}
	})
	defer stopObserver()

	handle, _, err := Start(Options{
		EngagementID:  "eng_uqgq",
		DriverTier:    "cli",
		LeaseDir:      t.TempDir(),
		TTL:           time.Hour,
		RenewInterval: time.Hour,
		Now:           func() time.Time { return now },
		Events:        w,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer handle.Stop()

	for renewal := 2; renewal <= int(idleRun/time.Minute); renewal++ {
		now = now.Add(time.Minute)
		if _, err := handle.s.renew(renewal); err != nil {
			t.Fatalf("renewal %d: %v", renewal, err)
		}
	}

	raw, err := os.ReadFile(filepath.Join(logDir, pevent.StreamFile))
	if err != nil {
		t.Fatalf("read event stream: %v", err)
	}

	var previous time.Time
	for _, event := range decodeJSONL(t, raw) {
		if event["event_type"] != string(pevent.LeaseRenewed) {
			continue
		}
		data, ok := event["data"].(map[string]interface{})
		if !ok {
			t.Fatalf("lease_renewed data = %#v, want object", event["data"])
		}
		observation, ok := data["effect_observation"].(map[string]interface{})
		if !ok {
			t.Fatalf("lease_renewed data = %#v, missing effect_observation", data)
		}
		observedAt, ok := observation["observed_at"].(string)
		if !ok {
			t.Fatalf("effect_observation = %#v, missing observed_at", observation)
		}
		sampledAt, err := time.Parse(time.RFC3339, observedAt)
		if err != nil {
			t.Fatalf("parse effect_observation.observed_at %q: %v", observedAt, err)
		}
		if !previous.IsZero() && sampledAt.Sub(previous) > maxSampleGap {
			t.Fatalf("idle effect-observation gap = %v from %s to %s, want at most %v", sampledAt.Sub(previous), previous, sampledAt, maxSampleGap)
		}
		previous = sampledAt
	}
	if previous.IsZero() {
		t.Fatal("idle run emitted no effect-observation samples")
	}
	if gap := now.Sub(previous); gap > maxSampleGap {
		t.Fatalf("idle run ended %v after its last effect-observation sample, want at most %v", gap, maxSampleGap)
	}
}
