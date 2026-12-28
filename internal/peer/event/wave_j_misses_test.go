package event

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
)

func commandData(command string) map[string]interface{} {
	return map[string]interface{}{"input": map[string]interface{}{"tool_input": map[string]interface{}{"command": command}}, "tool_info": map[string]interface{}{"tool_name": "command_execution"}}
}

func TestReaderMaxLineBytesCoversWriterMaxLineBytes(t *testing.T) {
	if ReaderMaxLineBytes < MaxLineBytes {
		t.Fatalf("ReaderMaxLineBytes = %d, want >= MaxLineBytes = %d", ReaderMaxLineBytes, MaxLineBytes)
	}
}

func TestWaveJMissEvidenceOriginalAppend(t *testing.T) {
	w, e := NewWriter(t.TempDir(), "s", "r")
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := w.Append("eng_miss", ToolUsePost, "codex", "worker", commandData("unknown-secret arg")); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	good, e := w.Append("eng_miss", ToolUsePost, "codex", "worker", commandData("rg needle ."))
	if e != nil {
		t.Fatal(e)
	}
	if good.Data["closed_set_misses"] != nil {
		t.Fatalf("known command counted as miss %+v", good.Data)
	}
	raw, e := os.ReadFile(w.path)
	if e != nil {
		t.Fatal(e)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 21 {
		t.Fatalf("recursive or missing evidence: %d", len(lines))
	}
	count := 0
	for _, line := range lines {
		var ev struct {
			Data struct {
				Misses map[string]map[string]int `json:"closed_set_misses"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			t.Fatal("torn event")
		}
		count += ev.Data.Misses["command"]["unknown-secret arg"]
	}
	if count != 20 {
		t.Fatalf("miss accounting vacuous: %d", count)
	}
}
func TestWaveJMissEvidenceOversize(t *testing.T) {
	w, e := NewWriter(t.TempDir(), "s", "r")
	if e != nil {
		t.Fatal(e)
	}
	data := commandData(strings.Repeat("x", MaxLineBytes+1))
	data["effect_observation"] = map[string]interface{}{"availability": "available", "observed_at": "2026-10-17T10:00:01Z", "last_effect_at": "2026-10-17T10:00:00Z", "added": 1, "deleted": 0}
	ev, e := w.Append("eng_miss", ToolUsePost, "codex", "worker", data)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(w.path)
	if e != nil {
		t.Fatal(e)
	}
	if len(raw) > MaxLineBytes+1 {
		t.Fatalf("cap lost: %d", len(raw))
	}
	counts, ok := ev.Data["closed_set_miss_counts"].(map[string]int)
	if !ok || counts["command"] != 1 || ev.Data["closed_set_miss_keys_lost"] != true {
		t.Fatalf("cap silently lost miss %+v", ev.Data)
	}
	effect, ok := ev.Data["effect_observation"].(map[string]interface{})
	if !ok || effect["availability"] != "unavailable" || effect["observed_at"] != ev.Timestamp || effect["added"] != nil || effect["last_effect_at"] != nil {
		t.Fatalf("cap retained stale effect %+v", effect)
	}
}
func TestWaveJEffectHookLifecycle(t *testing.T) {
	w, e := NewWriter(t.TempDir(), "s", "r")
	if e != nil {
		t.Fatal(e)
	}
	calls := 0
	old := w.SetEffectObserver("eng_hook", func() interface{} { t.Fatal("old observer retained"); return nil })
	stop := w.SetEffectObserver("eng_hook", func() interface{} {
		calls++
		return map[string]interface{}{"availability": "unavailable", "observed_at": "2026-10-17T10:00:02Z"}
	})
	old()
	for _, kind := range []EventType{ToolUsePre, ToolUsePost, LeaseRenewed, EngagementCaptured, EngagementFailed} {
		ev, e := w.Append("eng_hook", kind, "codex", "worker", map[string]interface{}{})
		if e != nil {
			t.Fatal(e)
		}
		if (ev.Data["effect_observation"] != nil) != (kind != ToolUsePre) {
			t.Fatalf("wrong hook seam %s %+v", kind, ev.Data)
		}
	}
	if calls != 4 {
		t.Fatalf("producer seams missed: %d", calls)
	}
	stop()
	ev, e := w.Append("eng_hook", ToolUsePost, "codex", "worker", nil)
	if e != nil {
		t.Fatal(e)
	}
	if ev.Data["effect_observation"] != nil {
		t.Fatal("cleanup retained observer")
	}
}

func TestWaveJSummaryShapeIsNotVocabularyMiss(t *testing.T) {
	w, e := NewWriter(t.TempDir(), "s", "r")
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		binary        string
		argc          interface{}
		miss, invalid bool
	}{
		{"git", 1, false, false}, {"git", -1, false, true}, {"git", nil, false, true}, {"git", 4097, false, true}, {"other", nil, false, false}, {"other", 1, false, true}, {"unknown-binary", 1, true, false},
	} {
		ev, e := w.Append("eng_shape", ToolUsePost, "codex", "worker", map[string]interface{}{"tool_info": map[string]interface{}{"tool_name": "command_execution"}, "command_summary": map[string]interface{}{"binary": tc.binary, "argc": tc.argc}})
		if e != nil {
			t.Fatal(e)
		}
		raw, e := json.Marshal(ev.Data)
		if e != nil {
			t.Fatal(e)
		}
		var got struct {
			Misses  map[string]map[string]int `json:"closed_set_misses"`
			Invalid map[string]int            `json:"closed_set_invalid"`
		}
		if e := json.Unmarshal(raw, &got); e != nil {
			t.Fatal(e)
		}
		if (got.Misses["command_summary.binary"][tc.binary] > 0) != tc.miss || (got.Invalid["command_summary"] > 0) != tc.invalid {
			t.Fatalf("binary=%s argc=%v evidence=%s", tc.binary, tc.argc, raw)
		}
	}
}
