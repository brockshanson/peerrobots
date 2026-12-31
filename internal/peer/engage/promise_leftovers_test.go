//go:build linux

package engage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestPromiseAnOldHistoryCopyIsDeletedUnderAnyName(t *testing.T) {
	for _, name := range []string{"plain", "app [old]"} {
		root := filepath.Join(t.TempDir(), name)
		reg, copied, live := filepath.Join(root, "registry"), filepath.Join(root, "scratch", "eng_old", historyFolder), filepath.Join(root, "scratch", "eng_live", historyFolder)
		if err := errors.Join(os.MkdirAll(copied, 0o700), os.MkdirAll(live, 0o700)); err != nil {
			t.Fatal(err)
		}
		for id, state := range map[string]registry.State{"eng_old": registry.StateError, "eng_live": registry.StateInvoking} {
			row := nudgeTestRow(id, "codex", nil, nil)
			row.State = state
			if err := registry.Create(reg, row); err != nil {
				t.Fatal(err)
			}
		}
		sweepHistory(reg, filepath.Join(root, "scratch"))
		if _, err := os.Stat(copied); err == nil {
			t.Errorf("%q: the old copy of the history is still there", name)
		}
		if _, err := os.Stat(live); err != nil {
			t.Errorf("%q: a running job lost its copy: %v", name, err)
		}
	}
}

func TestPromiseALeftSocketDoesNotStopALanding(t *testing.T) {
	opts, res, _ := hireWithPlant(t, gitTestRepo(t), func(lane string, _ *driver.Engagement) {
		if err := unix.Mknod(filepath.Join(lane, "s.sock"), unix.S_IFSOCK|0o600, 0); err != nil {
			t.Fatal(err)
		}
	})
	id := res.Voices[0].EngagementID
	preview, err := PreviewHireLand(t.Context(), opts, id, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyHireLand(t.Context(), opts, id, preview.PreviewID, HireLandOptions{}); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(opts.WorktreeRoot, id)); err == nil {
		t.Error("the folder is still there")
	}
}
