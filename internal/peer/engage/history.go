package engage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

const historyFolder = "history.git"

const historyClosed = "Git history is closed to this ask: "

func getsHistoryCopy(view *project.View, launcher driver.Launcher) bool {
	return view != nil && view.HistoryClosed() && launchReach(launcher).RunsCommands
}

func (r *launchRules) sayHistoryIsCopied(launcher driver.Launcher) {
	if r.workdir != "" || !getsHistoryCopy(r.view, launcher) {
		return
	}
	for i, note := range r.notes {
		if why, ok := strings.CutPrefix(note, historyClosed); ok {
			r.notes[i] = "this ask gets a copy of the Git history without credential files, because " + why
		}
	}
}

func openHistory(ctx context.Context, row *registry.Row, registryRoot string, launcher driver.Launcher, e *driver.Engagement, stderr io.Writer) func() {
	if !e.OwnScratch || !getsHistoryCopy(e.Project, launcher) {
		return func() {}
	}
	sweepHistory(registryRoot, filepath.Dir(*row.Workdir))
	dst := filepath.Join(*row.Workdir, historyFolder)
	remove := func() {
		if err := os.RemoveAll(dst); err != nil {
			fmt.Fprintf(stderr, "peer: %s: could not delete the copy of the Git history; delete it yourself: %v\n", row.Seat, err)
		}
	}
	remove()
	if err := e.Project.CopyHistory(ctx, dst); err != nil {
		if !errors.Is(err, project.ErrNoHistory) {
			fmt.Fprintf(stderr, "peer: %s: Git history stays closed to this ask: %v\n", row.Seat, err)
		}
		return func() {}
	}
	return remove
}

func sweepHistory(registryRoot, scratchRoot string) {
	copies, _ := fs.Glob(os.DirFS(scratchRoot), "*/"+historyFolder)
	for _, name := range copies {
		dir := filepath.Join(scratchRoot, filepath.FromSlash(name))
		row, err := registry.Load(registryRoot, filepath.Base(filepath.Dir(dir)))
		if err == nil && !slices.Contains([]registry.State{registry.StateMinting, registry.StateInvoking}, row.State) {
			_ = os.RemoveAll(dir)
		}
	}
}
