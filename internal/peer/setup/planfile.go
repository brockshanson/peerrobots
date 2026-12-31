package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

// ErrPlanFileUnsafe reports a plan that someone else could have written. The
// digest can't catch that: whoever writes a plan writes its digest too.
var ErrPlanFileUnsafe = errors.New("setup: refusing to use this plan file")

var errPlanReplaced = errors.New("setup: plan replaced while opening it")

func unsafePlan(path, why string) error {
	return fmt.Errorf("%w: %s %s; write a new one with peer-setup plan --out \"$HOME/.peerrobots/plan.json\"", ErrPlanFileUnsafe, path, why)
}

// ReadPlanFile checks and reads one open file, so nobody can swap it in between.
func ReadPlanFile(path string) (Plan, error) {
	f, err := openCurrentPlan(func() (*os.File, error) { return openPlanFile(path) })
	if err != nil {
		return Plan{}, err
	}
	defer f.Close()
	raw, err := io.ReadAll(f)
	if err != nil {
		return Plan{}, err
	}
	return LoadPlan(raw)
}

// The old file can open by its name for some milliseconds after it was replaced.
func openCurrentPlan(open func() (*os.File, error)) (*os.File, error) {
	f, err := open()
	for retries := 0; err == errPlanReplaced && retries < 8; retries++ {
		time.Sleep(5 * time.Millisecond << retries)
		f, err = open()
	}
	return f, err
}

func WritePlanFile(env Env, path string, pl Plan) error {
	raw, err := json.MarshalIndent(pl, "", "  ")
	if err != nil {
		return err
	}
	if own, err := DefaultReceiptPath(env); err == nil && filepath.Dir(own) == filepath.Dir(path) {
		if err := stateroot.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
	}
	return writeOwnerOnly(path, "plan", append(raw, '\n'))
}

func writeOwnerOnly(path, kind string, raw []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".peer-setup-"+kind+"-*")
	if err != nil {
		return fmt.Errorf("cannot stage %s in %s: %w", kind, dir, err)
	}
	staged := tmp.Name()
	defer os.Remove(staged)

	// On Windows, Chmod is only advisory: restrict the file while it is empty.
	if err := restrictReceiptACL(staged); err != nil {
		tmp.Close()
		return fmt.Errorf("setup: restrict staged %s to current user: %w", kind, err)
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(staged, 0o600); err != nil {
		return err
	}
	return fsutil.RenameReplace(staged, path)
}
