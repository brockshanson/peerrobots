package blob

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentBlobs(t *testing.T) {
	const rounds = 8
	proctest.Run(t, 3, nil, func(p *proctest.Process) {
		for i := range rounds {
			data := bytes.Repeat([]byte{byte(i), 0, 0xff}, 32000)
			digest := fmt.Sprintf("%x", sha256.Sum256(data))
			p.Barrier()
			r, err := Write(p.Dir, data)
			if err != nil || r.SHA256 != digest || r.Bytes != int64(len(data)) {
				t.Fatalf("write: %+v, %v", r, err)
			}
			if got, err := ReadResponse(p.Dir, digest, ""); err != nil || !bytes.Equal(got, data) {
				t.Fatalf("read %d bytes: %v", len(got), err)
			}
		}
	}, func(dir string) {
		files, err := os.ReadDir(filepath.Join(dir, "sha256"))
		if err != nil || len(files) != rounds {
			t.Fatalf("got %d files: %v", len(files), err)
		}
	})
}
