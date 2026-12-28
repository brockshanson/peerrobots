package gemini

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/peerrobots/peerrobots/internal/peer/authloc"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
)

var movedRoots = []string{"/usr/local/src", "/usr/src"}

func canLimitView(platform string) bool {
	return platform == "linux" && agyViewMeasuredLinux == agyVersionMeasuredLinux && (linuxBwrapProber().OK || bwrapRefused() != nil)
}

func bwrapRefused() error {
	if _, err := bwrapLookPath(); outerfence.BwrapRefused(err) {
		return err
	}
	return nil
}

func bwrapBack(platform string) bool {
	if platform != "linux" {
		return false
	}
	_, err := bwrapLookPath()
	return err == nil || outerfence.BwrapRefused(err)
}

func (d *Driver) buildViewSpawn(sh *scopedHome, addDir string, open opened, agyPath, logPath string, args []string) (_ outerSpawn, err error) {
	if err := bwrapRefused(); err != nil {
		return outerSpawn{}, err
	}
	bwrap, err := bwrapLookPath()
	if err != nil {
		return outerSpawn{}, fmt.Errorf("gemini: the read limit needs bubblewrap: %w", err)
	}
	var at [4]string
	for i, p := range []string{addDir, sh.Root, agyPath, logPath} {
		if at[i], err = jobplaces.Resolve(p); err != nil {
			return outerSpawn{}, fmt.Errorf("gemini: resolve a path for the read limit: %w", err)
		}
	}
	view := outerfence.LinuxView{
		ReadOnly: jobplaces.Tools(d.cfg.Getenv, "linux"),
		Writable: []string{at[0], at[1], at[3]},
		Hidden:   sh.hidden,
	}
	if !isSearchBoundary(at[0]) {
		view.Pinned = outerfence.LaneGitFile(at[0])
	}
	for _, location := range authloc.LinkedFiles(authloc.SeatGemini, "linux", d.authLocationVersion()) {
		if err := ownCopy(filepath.Join(sh.Root, filepath.FromSlash(location.Path))); err != nil {
			return outerSpawn{}, fmt.Errorf("gemini: copy the sign-in for the read limit: %w", err)
		}
	}
	view.Masked, _ = repositoryPrograms(addDir)
	open.showIn(&view, at[0])
	if !d.cfg.Ask || d.projectReads {
		if err := moveJobPlaces(&view, sh, at[0], open); err != nil {
			return outerSpawn{}, err
		}
	}
	view.ReadOnly = jobplaces.Existing(view.ReadOnly)
	stop, err := d.openShellSites(sh)
	if err != nil {
		return outerSpawn{}, err
	}
	return outerSpawn{
		Path: bwrap, Args: append(outerfence.LinuxViewArgv(view, at[2]), args...),
		wrapper: outerWrapperLinuxView, view: view, program: at[2], stop: stop,
	}, nil
}

func ownCopy(link string) error {
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	raw, err := os.ReadFile(link)
	if err != nil {
		return err
	}
	if err := os.Remove(link); err != nil {
		return err
	}
	return os.WriteFile(link, raw, 0o600)
}

func movedRoot() string {
	i := slices.IndexFunc(movedRoots, func(dir string) bool { return len(jobplaces.Existing([]string{dir})) == 1 })
	if i < 0 {
		return ""
	}
	return movedRoots[i]
}

func moveJobPlaces(view *outerfence.LinuxView, sh *scopedHome, worktree string, open opened) error {
	if view.MovedRoot = movedRoot(); view.MovedRoot == "" {
		return nil
	}
	if cache := open.cache; cache != "" {
		sh.goModules = filepath.Join(view.MovedRoot, "go-modules")
		for _, dir := range jobplaces.Existing(slices.Clone(open.modules)) {
			if below, err := filepath.Rel(cache, dir); err == nil && filepath.IsLocal(below) {
				view.Moved = append(view.Moved, outerfence.MovedPath{From: dir, To: filepath.Join(sh.goModules, below)})
			}
		}
	}
	pointer := filepath.Join(worktree, ".git")
	if open.project != "" {
		pointer = filepath.Join(movedProject(view.MovedRoot), ".git")
		open.move(view, open.project, movedProject(view.MovedRoot))
	}
	git, own := open.git, open.admin
	if git == "" || own == "" {
		return nil
	}
	admin, err := filepath.Rel(git, own)
	if err != nil {
		return nil
	}
	moved := filepath.Join(view.MovedRoot, "git")
	file := filepath.Join(sh.Root, "moved-git")
	if err := os.WriteFile(file, []byte("gitdir: "+filepath.Join(moved, admin)+"\n"), 0o600); err != nil {
		return fmt.Errorf("gemini: write the moved .git file: %w", err)
	}
	view.Pinned = slices.DeleteFunc(view.Pinned, func(p string) bool { return p == pointer })
	open.move(view, git, moved)
	view.Moved = append(view.Moved, outerfence.MovedPath{From: file, To: pointer})
	return nil
}

func verifyView(spawn outerSpawn) fenceVerdict {
	bwrap, err := bwrapLookPath()
	want := outerfence.LinuxViewArgv(spawn.view, spawn.program)
	switch {
	case err != nil || spawn.Path != bwrap:
		return fenceVerdict{Reason: "agy would not start through bubblewrap", HardRefuse: true}
	case len(spawn.Args) < len(want) || !slices.Equal(spawn.Args[:len(want)], want):
		return fenceVerdict{Reason: "the bubblewrap arguments do not match the read limit", HardRefuse: true}
	}
	for _, p := range slices.Concat(spawn.view.ReadOnly, spawn.view.Writable, spawn.view.Pinned, []string{spawn.program}) {
		if !filepath.IsAbs(p) || filepath.Dir(p) == p {
			return fenceVerdict{Reason: "the read limit has an empty or root path", HardRefuse: true}
		}
	}
	return fenceVerdict{Verified: true}
}

func (d *Driver) limitView() bool {
	d.viewLimit = canLimitView(runtime.GOOS)
	return d.viewLimit
}
