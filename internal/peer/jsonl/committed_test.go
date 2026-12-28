package jsonl

import (
	"errors"
	"strings"
	"testing"
)

func collect(t *testing.T, in string) ([]string, bool) {
	t.Helper()
	var got []string
	tail, err := ForEachCommitted(strings.NewReader(in), func(line []byte) error {
		got = append(got, string(line))
		return nil
	})
	if err != nil {
		t.Fatalf("ForEachCommitted(%q): %v", in, err)
	}
	return got, tail
}

func TestForEachCommitted_OnlyANewlineCommits(t *testing.T) {
	lines, tail := collect(t, "a\nb\n")
	if tail {
		t.Fatal("a fully newline-terminated input has no incomplete tail")
	}
	if len(lines) != 2 || lines[0] != "a" || lines[1] != "b" {
		t.Fatalf("lines = %q", lines)
	}

	lines, tail = collect(t, "a\nb\npart")
	if !tail {
		t.Fatal("an input ending without a newline has an incomplete tail")
	}
	if len(lines) != 2 {
		t.Fatalf("the uncommitted tail must never be yielded; lines = %q", lines)
	}

	lines, tail = collect(t, "{\"partial\"")
	if !tail || len(lines) != 0 {
		t.Fatalf("lines = %q, tail = %v", lines, tail)
	}

	lines, tail = collect(t, "")
	if tail || len(lines) != 0 {
		t.Fatalf("empty input: lines = %q, tail = %v", lines, tail)
	}
}

func TestForEachCommitted_SkipsBlankLinesAndJoinsLongRecords(t *testing.T) {
	lines, _ := collect(t, "a\n\n\nb\n")
	if len(lines) != 2 {
		t.Fatalf("blank lines must be skipped, got %q", lines)
	}

	long := strings.Repeat("x", 200*1024) // larger than the 64KiB read buffer
	lines, tail := collect(t, long+"\n")
	if tail || len(lines) != 1 || lines[0] != long {
		t.Fatalf("a record spanning multiple buffer fills must be reassembled whole (got %d lines, tail=%v)", len(lines), tail)
	}
}

func TestForEachCommitted_RecordOverMaxIsRejected(t *testing.T) {
	_, err := ForEachCommitted(strings.NewReader(strings.Repeat("x", MaxLineBytes+1)+"\n"), func([]byte) error { return nil })
	if !errors.Is(err, ErrLineTooLong) {
		t.Fatalf("expected ErrLineTooLong, got %v", err)
	}
}

func TestForEachCommitted_CallbackErrorStopsIteration(t *testing.T) {
	boom := errors.New("boom")
	seen := 0
	_, err := ForEachCommitted(strings.NewReader("a\nb\nc\n"), func([]byte) error {
		seen++
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("callback error must be returned verbatim, got %v", err)
	}
	if seen != 1 {
		t.Fatalf("iteration must stop at the failing record, saw %d", seen)
	}
}
