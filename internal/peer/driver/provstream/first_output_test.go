package provstream

import (
	"bytes"
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type unparseableMapper struct{}

func (unparseableMapper) Map([]byte) MapResult { return MapResult{Kind: MatchUnparseable} }

func TestFirstOutputCallbackObservesRawOutputOnce(t *testing.T) {
	tap := New(context.Background(), unparseableMapper{}, nil, "eng_first_output", "fake", StallConfig{})
	var calls atomic.Int32
	var observed time.Time
	tap.SetFirstOutputCallback(func(at time.Time) {
		calls.Add(1)
		observed = at
	})

	got, err := CopyAndTap(bytes.NewBufferString("\n"), tap)
	if err != nil {
		t.Fatalf("CopyAndTap: %v", err)
	}
	tap.Close()

	if string(got) != "\n" {
		t.Fatalf("captured output = %q", got)
	}
	if calls.Load() != 1 || observed.IsZero() {
		t.Fatalf("first-output callback calls=%d observed=%v, want one timestamped raw observation", calls.Load(), observed)
	}
}
