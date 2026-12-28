package registry

import (
	"strconv"
	"sync"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
)

func TestSave_WhileATailerHoldsTheRowOpen(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_open_reader"
	if err := Create(root, minimalRow(id, StateIdle, nil)); err != nil {
		t.Fatalf("seed Create: %v", err)
	}
	reader, err := fsutil.OpenShared(rowPath(root, id))
	if err != nil {
		t.Fatalf("open the row as a tailer would: %v", err)
	}
	defer reader.Close()

	const n = 16
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			row := minimalRow(id, StateIdle, nil)
			row.Name = "saved-under-reader-" + strconv.Itoa(i)
			errs[i] = Save(root, row)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Save[%d] with a reader holding the row open: %v", i, err)
		}
	}
	if _, err := Load(root, id); err != nil {
		t.Fatalf("row unreadable after Saves under an open reader: %v", err)
	}
}
