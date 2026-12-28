package idgen

import (
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
)

const fixedEngagementID = "eng_01k7m4h0000000000000000ask"

var engagementIDPattern = regexp.MustCompile(`^eng_[0-9abcdefghjkmnpqrstvwxyz]{26}$`)

type failReader struct{}

func (failReader) Read([]byte) (int, error) {
	panic("idgen: monotonic entropy source read by a delegation id mint")
}

func TestNewDelegationIDMintsSchemaConformingID(t *testing.T) {
	got, err := NewDelegationID()
	if err != nil {
		t.Fatalf("NewDelegationID: %v", err)
	}
	if !ValidDelegationID(got) {
		t.Fatalf("NewDelegationID = %q, want dlg_ plus lowercase Crockford ULID", got)
	}
}

func TestNewDelegationID_ConsecutiveMintsShareNoTimestampPrefix(t *testing.T) {
	first, err := NewDelegationID()
	if err != nil {
		t.Fatalf("NewDelegationID: %v", err)
	}
	second, err := NewDelegationID()
	if err != nil {
		t.Fatalf("NewDelegationID: %v", err)
	}
	if first[:len("dlg_")+10] == second[:len("dlg_")+10] {
		t.Fatalf("consecutive delegation ids share a timestamp-field prefix: %s / %s", first, second)
	}
}

func TestNewDelegationID_NeverUsesMonotonicEntropySource(t *testing.T) {
	saved := entropy
	entropy = failReader{}
	t.Cleanup(func() { entropy = saved })
	for i := 0; i < 8; i++ {
		if _, err := NewDelegationID(); err != nil {
			t.Fatalf("NewDelegationID call %d: %v", i+1, err)
		}
	}
}

func TestNewEngagementIDEnvironmentOverride(t *testing.T) {
	t.Setenv("PEER_ENGAGEMENT_ID", fixedEngagementID)

	for i := 0; i < 2; i++ {
		got, err := NewEngagementID()
		if err != nil {
			t.Fatalf("NewEngagementID call %d: %v", i+1, err)
		}
		if got != fixedEngagementID {
			t.Fatalf("NewEngagementID call %d = %q, want PEER_ENGAGEMENT_ID %q", i+1, got, fixedEngagementID)
		}
	}
}

func TestNewEngagementIDRejectsMalformedEnvironmentOverride(t *testing.T) {
	for _, override := range []string{
		"eng_01K7M4H0000000000000000ASK",
		"eng_" + strings.Repeat("a", 25),
		"eng_" + strings.Repeat("a", 27),
		"not-an-engagement-id",
	} {
		t.Run(override, func(t *testing.T) {
			t.Setenv("PEER_ENGAGEMENT_ID", override)

			got, err := NewEngagementID()
			if err == nil {
				t.Fatalf("NewEngagementID = %q, want malformed PEER_ENGAGEMENT_ID rejection", got)
			}
		})
	}
}

func TestNewEngagementIDMintsSchemaConformingIDWithoutOverride(t *testing.T) {
	t.Setenv("PEER_ENGAGEMENT_ID", "")

	got, err := NewEngagementID()
	if err != nil {
		t.Fatalf("NewEngagementID: %v", err)
	}
	if !engagementIDPattern.MatchString(got) {
		t.Fatalf("NewEngagementID = %q, want eng_ plus lowercase Crockford ULID", got)
	}
}

func TestFixtureOverridesRequireTestBuild(t *testing.T) {
	saved := fixtureOverridesAllowed
	fixtureOverridesAllowed = func() bool { return false }
	t.Cleanup(func() { fixtureOverridesAllowed = saved })
	t.Setenv("PEER_ENGAGEMENT_ID", fixedEngagementID)
	t.Setenv("PEER_DELEGATION_ID", "dlg_01k7m4h0000000000000000ask")

	engagementID, err := NewEngagementID()
	if err != nil {
		t.Fatalf("NewEngagementID: %v", err)
	}
	if engagementID == fixedEngagementID {
		t.Fatalf("production-style NewEngagementID accepted PEER_ENGAGEMENT_ID %q", fixedEngagementID)
	}
	delegationID, err := NewDelegationID()
	if err != nil {
		t.Fatalf("NewDelegationID: %v", err)
	}
	if delegationID == "dlg_01k7m4h0000000000000000ask" {
		t.Fatal("production-style NewDelegationID accepted PEER_DELEGATION_ID")
	}
}

// The sleep makes an unguarded entropy source overlap deterministically.
type overlapDetector struct {
	inner   ulid.MonotonicReader
	busy    atomic.Int32
	overlap atomic.Bool
}

func (o *overlapDetector) enter() func() {
	if o.busy.Add(1) > 1 {
		o.overlap.Store(true)
	}
	time.Sleep(time.Millisecond)
	return func() { o.busy.Add(-1) }
}

func (o *overlapDetector) Read(p []byte) (int, error) {
	defer o.enter()()
	return o.inner.Read(p)
}

func (o *overlapDetector) MonotonicRead(ms uint64, p []byte) error {
	defer o.enter()()
	return o.inner.MonotonicRead(ms, p)
}

func TestNewEngagementID_ConcurrentMintsAreSerializedAndDistinct(t *testing.T) {
	saved := entropy
	detector := &overlapDetector{inner: saved.(ulid.MonotonicReader)}
	entropy = detector
	t.Cleanup(func() { entropy = saved })

	const n = 64
	ids := make(chan string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("concurrent mint panicked: %v", r)
				}
			}()
			id, err := NewEngagementID()
			if err != nil {
				t.Error(err)
				return
			}
			ids <- id
		}()
	}
	wg.Wait()
	close(ids)
	if detector.overlap.Load() {
		t.Fatal("two mints read the monotonic entropy at the same time")
	}
	seen := map[string]bool{}
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate engagement id %s", id)
		}
		seen[id] = true
	}
	if len(seen) != n {
		t.Fatalf("minted %d ids, want %d", len(seen), n)
	}
}

func TestDelegationIDFixtureSeam(t *testing.T) {
	t.Setenv("PEER_DELEGATION_ID", "dlg_01k7m4h0000000000000000ask")
	if got, err := NewDelegationID(); err != nil || got != "dlg_01k7m4h0000000000000000ask" {
		t.Fatalf("NewDelegationID = %q, %v", got, err)
	}
	t.Setenv("PEER_DELEGATION_ID", "dlg_nope")
	if _, err := NewDelegationID(); err == nil {
		t.Fatal("a malformed PEER_DELEGATION_ID was accepted")
	}
}
