package registry

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentRegistryRows(t *testing.T) {
	const workers, rounds = 3, 6
	seed := fixtureRow(t, "valid-single.json")
	id := seed.EngagementID
	admission, _ := MCPAdmissionOf(seed)
	proctest.Run(t, workers, nil, func(p *proctest.Process) {
		if err := Create(p.Dir, seed); err == nil {
			if err := os.Mkdir(filepath.Join(p.Dir, "winner"), 0o700); err != nil {
				t.Fatal(err)
			}
		} else if !errors.Is(err, ErrExists) {
			t.Fatal(err)
		}
		p.Barrier()
		for i := range rounds {
			mark := fmt.Sprintf("%c%d", 'x'+p.Index, i)
			if _, err := Update(p.Dir, id, func(r *Row) error { r.Name += mark; return nil }); err != nil {
				t.Fatal(err)
			}
			current, err := Load(p.Dir, id)
			if err != nil || !strings.Contains(current.Name, mark) {
				t.Fatalf("lost %q: %+v, %v", mark, current, err)
			}
			row := minimalRow("eng_snapshot", StateIdle, nil)
			row.Name, row.Workdir = mark, &mark
			if err := Save(p.Dir, row); err != nil {
				t.Fatal(err)
			}
			if got, err := Load(p.Dir, row.EngagementID); err != nil || got.Workdir == nil || got.Name != *got.Workdir {
				t.Fatalf("mixed snapshot: %+v, %v", got, err)
			}
		}
	}, func(dir string) {
		if _, err := os.Stat(filepath.Join(dir, "winner")); err != nil {
			t.Fatal(err)
		}
		row, err := Load(dir, id)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := MCPAdmissionOf(row); !ok || !reflect.DeepEqual(got, admission) {
			t.Fatal("changed admission")
		}
		for w := range workers {
			for i := range rounds {
				mark := fmt.Sprintf("%c%d", 'x'+w, i)
				if strings.Count(row.Name, mark) != 1 {
					t.Errorf("expected %q once in %q", mark, row.Name)
				}
			}
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if !entry.IsDir() && !IsRowFileName(entry.Name()) && filepath.Ext(entry.Name()) != ownSuffix {
				t.Errorf("left %s behind", entry.Name())
			}
		}
	})
}
