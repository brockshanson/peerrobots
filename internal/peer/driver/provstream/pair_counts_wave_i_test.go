package provstream

import (
	"context"
	"testing"
)

type fixedPairMapper struct{ result MapResult }

func (m fixedPairMapper) Map([]byte) MapResult { return m.result }

func TestWaveIPairCounts_ExplicitAndLegacyCompatibility(t *testing.T) {
	cases := []struct {
		name        string
		result      MapResult
		open, close int
	}{
		{"legacy-single", MapResult{Kind: MatchOK, PairOpened: true, PairClosed: true}, 1, 1},
		{"legacy-absent", MapResult{Kind: MatchOK}, 0, 0},
		{"explicit", MapResult{Kind: MatchOK, PairsOpened: 3, PairsClosed: 2}, 3, 2},
		{"both-no-double-count", MapResult{Kind: MatchOK, PairsOpened: 3, PairsClosed: 2, PairOpened: true, PairClosed: true}, 3, 2},
		{"independent-fallback", MapResult{Kind: MatchOK, PairsOpened: 2, PairOpened: true, PairClosed: true}, 2, 1},
		{"negative-not-authority", MapResult{Kind: MatchOK, PairsOpened: -1, PairsClosed: -1, PairOpened: true, PairClosed: true}, 0, 0},
		{"unmatched-not-counted", MapResult{Kind: MatchUnmatched, PairsOpened: 3, PairsClosed: 2, PairOpened: true, PairClosed: true}, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tap := New(context.Background(), fixedPairMapper{tc.result}, nil, "eng", "claude", StallConfig{})
			tap.Line([]byte(`one record`))
			tap.Close()
			cov := tap.Coverage()
			if cov.PairsOpened != tc.open || cov.PairsClosed != tc.close {
				t.Fatalf("coverage=%+v want %d/%d", cov, tc.open, tc.close)
			}
		})
	}
}
