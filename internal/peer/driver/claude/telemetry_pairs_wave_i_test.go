package claude

import (
	"context"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
)

func TestWaveIClaudeCoverage_ParallelAndCombinedResults(t *testing.T) {
	for _, combined := range []bool{false, true} {
		rec := &telemetryRecorder{}
		tap := provstream.New(context.Background(), newTelemetryMapper(t.TempDir()), rec, "eng", "claude", provstream.StallConfig{})
		tap.Line([]byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Read","input":{}},{"type":"tool_use","id":"b","name":"Grep","input":{}}]}}`))
		if combined {
			tap.Line([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"a"},{"type":"tool_result","tool_use_id":"b","content":"b"}]}}`))
		} else {
			tap.Line([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"a"}]}}`))
			tap.Line([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"b","content":"b"}]}}`))
		}
		tap.Close()
		cov := tap.Coverage()
		if cov.PairsOpened != 2 || cov.PairsClosed != 2 || len(rec.snapshot()) != 4 {
			t.Fatalf("combined=%v coverage=%+v events=%d", combined, cov, len(rec.snapshot()))
		}
	}
}

func TestWaveIClaudeCoverage_PartialAndRejectedBlocks(t *testing.T) {
	rec := &telemetryRecorder{}
	tap := provstream.New(context.Background(), newTelemetryMapper(t.TempDir()), rec, "eng", "claude", provstream.StallConfig{})
	tap.Line([]byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Read","input":{}},{"type":"tool_use","id":"a","name":"Read","input":{}},{"type":"tool_use","id":"b","name":"Glob","input":{}},{"type":"tool_use","id":"bad","name":"Bash","input":{}},{"type":"tool_use","id":"null","name":"Read"}]}}`))
	tap.Line([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"a"},{"type":"tool_result","tool_use_id":"a","content":"a"},{"type":"tool_result","tool_use_id":"orphan","content":"x"}]}}`))
	tap.Close()
	cov := tap.Coverage()
	if cov.PairsOpened != 2 || cov.PairsClosed != 1 || len(rec.snapshot()) != 3 {
		t.Fatalf("partial/rejected coverage=%+v events=%d", cov, len(rec.snapshot()))
	}
}
