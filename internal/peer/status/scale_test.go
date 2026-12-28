package status

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

const (
	scaleLines = 50000

	scaleBudget = 10 * time.Second
)

func TestD10_IfVersionScanAcceptanceNumber(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a 50k-line synthetic log")
	}
	dir := t.TempDir()
	row := baseRow("eng_scale", registry.StateInvoking)
	row.CreatedAt = "2026-08-18T10:00:00Z"
	writeRow(t, dir, row)

	logDir := filepath.Join(dir, "events")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := 0; i < scaleLines; i++ {
		id := "eng_other_" + strconv.Itoa(i%97)
		if i%97 == 0 {
			id = "eng_scale"
		}
		b.WriteString(eventLine(id, "tool_use_pre", "2026-08-18T10:00:01Z",
			toolData("bash", "tu_"+strconv.Itoa(i), "pre", "echo hello world")))
	}
	path := filepath.Join(logDir, pevent.StreamFile)
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	opts := Options{
		RegistryRoot: dir,
		LogDir:       logDir,
		EngagementID: "eng_scale",
		Now:          at(10, 5, 0),
	}
	first, err := Query(opts)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}

	opts.IfVersion = first.StatusVersion
	start := time.Now()
	second, err := Query(opts)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Query --if-version: %v", err)
	}
	if !second.Unchanged {
		t.Fatalf("--if-version did not match on an unmodified log")
	}

	t.Logf("D10 ACCEPTANCE NUMBER: --if-version over %d log lines (%.1f MB) took %s",
		scaleLines, float64(info.Size())/(1024*1024), elapsed.Round(time.Millisecond))

	if elapsed > scaleBudget {
		t.Fatalf("--if-version over %d lines took %s, budget %s. This bound is a change-of-algorithm alarm; if the scan is still one pass, the log has simply outgrown the no-index decision, which should be revisited with this number.",
			scaleLines, elapsed, scaleBudget)
	}
}
