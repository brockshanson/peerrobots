package engage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentLandRecords(t *testing.T) {
	const workers, family = 3, "eng_family"
	previewID := func(i int) string { return fmt.Sprintf("lnd_%032x", i) }
	write := func(path string, v any) {
		t.Helper()
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := landWriteFile(path, data); err != nil {
			t.Fatal(err)
		}
	}
	proctest.Run(t, workers, nil, func(p *proctest.Process) {
		id := previewID(p.Index)
		preview := HireLandPreview{PreviewID: id, FamilyEngagementID: family, VoiceEngagementID: fmt.Sprintf("eng_%d", p.Index)}
		preview.EffectsDigest = landDigest(&preview)
		write(filepath.Join(p.Dir, id+".preview.json"), preview)
		p.Barrier()
		for i := range workers {
			data, err := os.ReadFile(filepath.Join(p.Dir, previewID(i)+".preview.json"))
			var got HireLandPreview
			if err != nil || json.Unmarshal(data, &got) != nil || got.PreviewID != previewID(i) || got.EffectsDigest != landDigest(&got) {
				t.Fatalf("preview %d: %s, %v", i, data, err)
			}
		}

		base := filepath.Join(p.Dir, previewID(0))
		for turn := range workers {
			var release func()
			if turn == p.Index {
				var err error
				release, err = landAcquire(p.Dir, landFamilyKey(family))
				if err != nil {
					t.Fatal(err)
				}
			}
			p.Barrier()
			if turn == p.Index {
				if turn == 0 {
					if err := landWriteFile(landClaimPath(p.Dir, family), []byte(previewID(0))); err != nil {
						t.Fatal(err)
					}
				}
				j, err := readLandJournal(base+".journal.jsonl", time.Now)
				if err != nil || len(j.entries) != turn {
					t.Fatalf("before step %d: %+v %v", turn, j, err)
				}
				if err := j.append(landJournalEntry{Step: fmt.Sprint(turn)}); err != nil {
					t.Fatal(err)
				}
				if turn == workers-1 {
					write(base+".receipt.json", HireLandReceipt{PreviewID: previewID(0), FamilyEngagementID: family})
				}
			} else if unexpected, err := landAcquire(p.Dir, landFamilyKey(family)); err == nil {
				unexpected()
				t.Fatal("two land writers")
			} else if code, _ := HireLandRefusalCode(err); code != LandApplyInProgress {
				t.Fatal(err)
			}
			p.Barrier()
			if owner, err := landReadClaim(p.Dir, family); err != nil || owner != previewID(0) {
				t.Fatalf("claim %q: %v", owner, err)
			}
			if release != nil {
				release()
			}
			p.Barrier()
		}
		data, err := os.ReadFile(base + ".receipt.json")
		var receipt HireLandReceipt
		if err != nil || json.Unmarshal(data, &receipt) != nil || receipt.PreviewID != previewID(0) || receipt.FamilyEngagementID != family {
			t.Fatalf("receipt: %s, %v", data, err)
		}
	}, func(dir string) {
		j, err := readLandJournal(filepath.Join(dir, previewID(0)+".journal.jsonl"), time.Now)
		if err != nil || len(j.entries) != workers {
			t.Fatalf("journal: %+v %v", j, err)
		}
		for i, e := range j.entries {
			if e.Step != fmt.Sprint(i) || e.At == "" {
				t.Fatalf("step %d: %+v", i, e)
			}
		}
	})
}

func TestConcurrentArchiveRecovery(t *testing.T) {
	proctest.Run(t, 2, nil, func(p *proctest.Process) {
		opts := HireOptions{ArchiveRoot: p.Dir}
		for _, tc := range []struct {
			stamp  string
			legacy bool
		}{{"20261201T020304.123456789Z", false}, {"20261201T020304.000000000Z", false}, {"20261201T020304Z", true}} {
			if p.Index == 0 {
				for _, ext := range []string{".bundle", ".tar.gz"} {
					if err := os.WriteFile(filepath.Join(p.Dir, "eng_voice-"+tc.stamp+ext), []byte("pair"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			p.Barrier()
			at, found, err := existingKillArchive(t.Context(), opts, "eng_voice")
			if err != nil || found != tc.legacy || (found && at != "2026-12-01T02:03:04Z") {
				t.Fatalf("stamp %s before manifest: found=%t, %q, %v", tc.stamp, found, at, err)
			}
			p.Barrier()
		}
	}, nil)
}
