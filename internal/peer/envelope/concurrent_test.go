package envelope

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentEnvelopeReplacement(t *testing.T) {
	proctest.Run(t, 3, nil, func(p *proctest.Process) {
		e := baseSuccessEnvelope()
		for i := range 12 {
			body := strings.Repeat(fmt.Sprint(p.Index), 8192*(p.Index+1))
			e.Response.BlobPath = body
			e.Response.Bytes = int64(len(body))
			p.Barrier()
			if _, _, err := Store(p.Dir, e); err != nil {
				t.Fatal(err)
			}
			got, err := LoadLatest(p.Dir, e.EngagementID)
			if err != nil {
				t.Fatal(err)
			}
			r := got.Response
			if r == nil || len(r.BlobPath) == 0 || int64(len(r.BlobPath)) != r.Bytes || strings.Trim(r.BlobPath, r.BlobPath[:1]) != "" {
				t.Fatalf("torn turn in round %d", i)
			}
		}
	}, nil)
}

func TestConcurrentEnvelopeFirstWriter(t *testing.T) {
	proctest.Run(t, 4, nil, func(p *proctest.Process) {
		e := baseSuccessEnvelope()
		e.Response.BlobPath = fmt.Sprint(p.Index)
		_, _, won, err := StoreIfAbsent(p.Dir, e)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ReadTurn(p.Dir, e.EngagementID, e.Turn)
		if err != nil || got.Response == nil || won != (got.Response.BlobPath == e.Response.BlobPath) {
			t.Fatalf("claim %t disagrees with receipt: %v, %v", won, got, err)
		}
		if won {
			if err := os.Mkdir(filepath.Join(p.Dir, "winner"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}, func(dir string) {
		if _, err := os.Stat(filepath.Join(dir, "winner")); err != nil {
			t.Fatal(err)
		}
		if n, err := RecoverStaged(dir, "eng_test"); err != nil || n != 0 {
			t.Fatalf("recovered %d after publication: %v", n, err)
		}
	})
}
