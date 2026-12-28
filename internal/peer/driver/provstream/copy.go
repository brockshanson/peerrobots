package provstream

import (
	"bufio"
	"fmt"
	"io"
)

// MaxTapLineBytes bounds a single line handed to the Tap (matching the
// codex.go:278 scanner sizing this package must not regress). A line
// longer than this is NOT fed to the tap (recorded via RecordScannerError
// instead), but — critically — the capture buffer below is NEVER bounded
// by this limit: CopyAndTap reads with bufio.Reader.ReadBytes, which grows
// without this ceiling, so an oversized line still lands in the returned
// capture bytes byte-for-byte — the result path must never depend on the
// telemetry path.
const MaxTapLineBytes = 16 * 1024 * 1024

// CopyAndTap is the shared "runner owns the pipe, one copy loop"
// mechanism, used identically by codex/runner.go and gemini/runner.go. It
// reads r to completion, appending every byte to the returned capture
// slice UNCONDITIONALLY (before and independent of the tap), while also
// splitting the stream on newlines and handing each complete line to
// tap.Line (non-blocking, drop-and-count on a full queue).
//
// tap may be nil: CopyAndTap still returns the exact same capture bytes a
// plain io.ReadAll would (the loop below is unconditional on tap), so
// "tap == nil" is byte-identical to a plain cmd.Stdout = &buffer capture.
func CopyAndTap(r io.Reader, tap *Tap) ([]byte, error) {
	reader := bufio.NewReaderSize(r, 64*1024)
	var buf []byte
	for {
		chunk, err := reader.ReadBytes('\n')
		if len(chunk) > 0 {
			buf = append(buf, chunk...)
			line := chunk
			if len(line) > 0 && line[len(line)-1] == '\n' {
				line = line[:len(line)-1]
			}
			if len(line) > 0 {
				if len(line) > MaxTapLineBytes {
					// Bytes DID arrive — this line is just too big to
					// hand to the mapper. Record the raw
					// observation before recording the decoder abort, or
					// a provider emitting nothing but oversized lines
					// reads downstream as a silent pipe.
					tap.NoteRaw(len(line))
					tap.RecordScannerError(fmt.Errorf("line too long: %d bytes (> %d)", len(line), MaxTapLineBytes))
				} else {
					cp := make([]byte, len(line))
					copy(cp, line)
					tap.Line(cp)
				}
			} else {
				// A newline-only record is still output for the first-output clock.
				tap.NoteRaw(len(chunk))
			}
		}
		if err != nil {
			if err == io.EOF {
				return buf, nil
			}
			return buf, err
		}
	}
}
