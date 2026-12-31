package gemini

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentConversation(t *testing.T) {
	id := "conv-1"
	e := testEngagement()
	write := func(home, generation string) {
		dir := filepath.Join(home, filepath.FromSlash(conversationsRelDir))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range conversationFiles(id) {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(generation), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	save := func(root, generation string) {
		var warnings strings.Builder
		d := &Driver{cfg: Config{SessionRoot: root, Stderr: &warnings}}
		sh := &scopedHome{Root: t.TempDir()}
		write(sh.Root, generation)
		d.keepConversation(e, sh, &envelope.Envelope{Continuation: envelope.Continuation{ID: &id}})
		if warnings.Len() > 0 {
			t.Fatal(warnings.String())
		}
	}
	read := func(root string) string {
		d := &Driver{cfg: Config{SessionRoot: root}}
		sh := &scopedHome{Root: t.TempDir()}
		if err := d.restoreConversation(e, sh, id); err != nil {
			t.Fatal(err)
		}
		var generation string
		for i, name := range conversationFiles(id) {
			got, err := os.ReadFile(filepath.Join(sh.Root, filepath.FromSlash(conversationsRelDir), name))
			if err != nil || len(got) == 0 || (i > 0 && string(got) != generation) {
				t.Fatalf("%s = %q, DB was %q: %v", name, got, generation, err)
			}
			generation = string(got)
		}
		return generation
	}
	proctest.Run(t, 3, func(dir string) { save(dir, "seed") }, func(p *proctest.Process) {
		for i := range 16 {
			p.Barrier()
			if p.Index != 0 {
				save(p.Dir, fmt.Sprintf("%d/%d", p.Index, i))
			}
			read(p.Dir)
			if p.Index == 0 {
				read(p.Dir)
			}
		}
	}, func(dir string) {
		if got := read(dir); got != "1/15" && got != "2/15" {
			t.Fatalf("expected a final-round database, got %q", got)
		}
	})
}
