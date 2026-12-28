// Package jsonl reads append-only JSONL records under the one rule that
// makes a concurrent reader safe against a concurrent writer:
//
//	ONLY A NEWLINE COMMITS A RECORD.
//
// A file being appended to by another process can be observed at any instant,
// including partway through a write. The final bytes of such an observation
// may be a half-written record — an INCOMPLETE TAIL. It is not corruption: it
// is a record that is not there yet, and it will parse fine a moment later.
//
// bufio.Scanner cannot express this distinction. It yields a trailing
// fragment as if it were a complete line and never reports whether the input
// ended with a newline, so every Scanner-based JSONL reader in this repo
// would otherwise treat "a writer is mid-append" as "this file is corrupt".
// For a fail-loud consumer — agent bindings, ledger intents — that turns a
// transient into a permanent, self-perpetuating error: the reader reports
// corruption, the caller retries, the same bytes are rescanned, forever.
//
// ForEachCommitted separates the two. A malformed COMPLETE record is still
// the caller's to reject as loudly as it likes; an incomplete tail is
// reported as a fact about the observation, never as an error.
package jsonl

import (
	"bufio"
	"errors"
	"io"
)

// MaxLineBytes bounds a single record, preserving the cap the bufio.Scanner
// readers this package replaces carried (Scanner's max token size). A file
// with no newline in the first MaxLineBytes is reported as ErrLineTooLong
// rather than read into unbounded memory.
const MaxLineBytes = 1 << 20

// ErrLineTooLong is returned when a record exceeds MaxLineBytes.
var ErrLineTooLong = errors.New("jsonl: record exceeds maximum line length")

// ForEachCommitted calls fn once for each newline-terminated, non-empty line
// in r, in order. Blank lines are skipped, matching every reader this
// replaces.
//
// It returns incompleteTail=true when r ended with bytes not terminated by a
// newline. Those bytes are NEVER passed to fn — they are not a record yet.
// What that means is the caller's to decide, and the two answers in this repo
// differ: a poller re-reading the file (agentbind) ignores it and sees the
// finished record on the next pass, while a one-shot reader of a file whose
// writer has already exited (ledger intents at harvest) has to report it,
// because for that caller no later pass exists.
//
// The line passed to fn is only valid until fn returns; retain a copy.
// An error from fn is returned verbatim and stops iteration.
func ForEachCommitted(r io.Reader, fn func(line []byte) error) (incompleteTail bool, err error) {
	br := bufio.NewReaderSize(r, 64*1024)
	var buf []byte
	for {
		frag, readErr := br.ReadSlice('\n')
		if len(buf)+len(frag) > MaxLineBytes {
			return false, ErrLineTooLong
		}
		if errors.Is(readErr, bufio.ErrBufferFull) {
			buf = append(buf, frag...)
			continue
		}
		if errors.Is(readErr, io.EOF) {
			return len(buf)+len(frag) > 0, nil
		}
		if readErr != nil {
			return false, readErr
		}
		line := frag[:len(frag)-1]
		if len(buf) > 0 {
			buf = append(buf, line...)
			line = buf
		}
		if len(line) > 0 {
			if err := fn(line); err != nil {
				return false, err
			}
		}
		buf = buf[:0]
	}
}
