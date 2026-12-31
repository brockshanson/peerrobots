package engage

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentAttachments(t *testing.T) {
	input, err := FreezeBytes("01-report.txt", bytes.Repeat([]byte("a"), 256<<10))
	if err != nil {
		t.Fatal(err)
	}
	proctest.Run(t, 3, nil, func(p *proctest.Process) {
		for i := range 12 {
			scratch := filepath.Join(p.Dir, fmt.Sprint(i))
			if err := os.MkdirAll(scratch, 0o700); err != nil {
				t.Fatal(err)
			}
			p.Barrier()
			if p.Index != 2 {
				_, _, err := copyAttachments(scratch, []FrozenAttachment{input}, false)
				if err == nil {
					if err := os.Mkdir(filepath.Join(scratch, fmt.Sprintf("won-%d", p.Index)), 0o700); err != nil {
						t.Fatal(err)
					}
				} else if !errors.Is(err, os.ErrExist) {
					t.Fatal(err)
				}
			}
			path := filepath.Join(scratch, "attached", input.Metadata.Name)
			deadline := time.Now().Add(3 * time.Second)
			for {
				data, err := fsutil.ReadFile(path)
				if os.IsNotExist(err) && time.Now().Before(deadline) {
					continue
				}
				if err != nil || !bytes.Equal(input.data, data) {
					t.Fatalf("round %d: visible attachment has %d bytes: %v", i, len(data), err)
				}
				break
			}
			p.Barrier()
			if wins, err := filepath.Glob(filepath.Join(scratch, "won-*")); err != nil || len(wins) != 1 {
				t.Fatalf("round %d: %d winners: %v", i, len(wins), err)
			}
			if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 1 {
				t.Fatalf("round %d: files left after copy: %d: %v", i, len(entries), err)
			}
			if err := verifyAttachments(scratch, []envelope.Attachment{input.Metadata}); err != nil {
				t.Fatal(err)
			}
		}
	}, nil)
}
