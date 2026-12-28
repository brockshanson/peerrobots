package event

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestLiveStreamZeroRejects(t *testing.T) {
	path := os.Getenv("PEERROBOTS_LIVE_EVENTS")
	if path == "" {
		t.Skip("PEERROBOTS_LIVE_EVENTS not set; this oracle only runs against an explicit absolute path")
	}

	minStr := os.Getenv("PEERROBOTS_LIVE_EVENTS_MIN")
	if minStr == "" {
		t.Fatal("PEERROBOTS_LIVE_EVENTS_MIN must be set to an integer floor; an oracle with no floor passes vacuously on a truncated file")
	}
	min, err := strconv.Atoi(minStr)
	if err != nil {
		t.Fatalf("PEERROBOTS_LIVE_EVENTS_MIN %q is not an integer: %v", minStr, err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	sum := sha256.Sum256(raw)
	lineCount := 0
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(l) != "" {
			lineCount++
		}
	}
	fmt.Printf("PEERROBOTS_LIVE_EVENTS=%s sha256=%s non-empty-lines=%d\n", path, hex.EncodeToString(sum[:]), lineCount)

	if lineCount < min {
		t.Fatalf("live stream has %d non-empty lines, below the floor %d — a shrinking corpus is a failure even at 0 rejects", lineCount, min)
	}

	scanner := bufio.NewScanner(strings.NewReader(string(raw)))
	scanner.Buffer(make([]byte, 0, 64*1024), ReaderMaxLineBytes)
	lineNo := 0
	rejects := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		ev, decErr := DecodeEventStrict([]byte(line))
		if decErr != nil {
			rejects++
			t.Errorf("line %d (event_id=%q) rejected: %v", lineNo, ev.EventID, decErr)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan %s: %v", path, err)
	}

	if rejects > 0 {
		t.Fatalf("%d/%d live events failed strict decode", rejects, lineCount)
	}
}

func TestLiveStreamReaderAcceptsLargeRecord(t *testing.T) {
	line := `{"schema_version":"2.0.0","event_id":"550e8400-e29b-41d4-a716-446655440000","timestamp":"2026-08-06T00:00:00Z","event_type":"agent_complete","agent_id":"claude","role_id":"peer","data":{"payload":"` + strings.Repeat("x", 128*1024) + `"}}`
	scanner := bufio.NewScanner(strings.NewReader(line + "\n"))
	scanner.Buffer(make([]byte, 0, 64*1024), ReaderMaxLineBytes)
	if !scanner.Scan() {
		t.Fatalf("reader did not accept a valid %d-byte record: %v", len(line), scanner.Err())
	}
	if _, err := DecodeEventStrict(scanner.Bytes()); err != nil {
		t.Fatalf("DecodeEventStrict(valid large record): %v", err)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan valid large record: %v", err)
	}
}
