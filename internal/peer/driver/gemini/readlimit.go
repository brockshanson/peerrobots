package gemini

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/authloc"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func (d *Driver) buildSpawn(ctx context.Context, sh *scopedHome, addDir string, open opened, agyPath, logPath string, args []string) (outerSpawn, error) {
	if d.jobFence {
		return d.buildJobSpawn(ctx, sh, addDir, open, agyPath, logPath, args)
	}
	if d.viewLimit {
		spawn, err := d.buildViewSpawn(sh, addDir, open, agyPath, logPath, args)
		if err != nil {
			return spawn, err
		}
		if err := d.checkLinux(ctx, spawn, sh, addDir, agyPath, open.closed); err != nil {
			return outerSpawn{}, errors.Join(err, spawn.close())
		}
		return spawn, nil
	}
	spawn, err := buildOuterSpawn(sh, addDir, runtime.GOOS, d.cfg.Getenv, agyPath, args)
	if err == nil {
		err = d.checkLinux(ctx, spawn, sh, addDir, agyPath, open.closed)
	}
	if err == nil {
		err = d.checkWindows(ctx, sh, addDir, agyPath)
	}
	if err == nil {
		err = d.openHelper(ctx, sh, &spawn)
	}
	return spawn, err
}

func (d *Driver) checkLinux(ctx context.Context, spawn outerSpawn, sh *scopedHome, addDir, agyPath string, closed []string) error {
	if d.standIn || spawn.wrapper != outerWrapperLinuxView && spawn.wrapper != outerWrapperLinuxBwrap {
		return nil
	}
	if err := linuxNestedCheck(); err != nil {
		return err
	}
	if err := d.quickCheckLinux(ctx, spawn, sh, addDir, closed); err != nil || d.cfg.checkJob == nil {
		return err
	}
	store := &selfcheck.Store{Dir: outerfence.ResultsDir(d.cfg.Getenv, d.cfg.RealHome), Tell: d.cfg.Stderr}
	if err := d.cfg.checkJob(ctx, d, store, d.linuxKey(sh, spawn, addDir), agyPath); err != nil {
		return fmt.Errorf("gemini: %w", err)
	}
	return nil
}

func (d *Driver) checkWindows(ctx context.Context, sh *scopedHome, addDir, agyPath string) error {
	if runtime.GOOS != "windows" || !d.checked() {
		return nil
	}
	store := &selfcheck.Store{Dir: outerfence.ResultsDir(d.cfg.Getenv, d.cfg.RealHome), Tell: d.cfg.Stderr}
	if err := d.cfg.checkJob(ctx, d, store, d.windowsKey(sh, addDir), agyPath); err != nil {
		return fmt.Errorf("gemini: %w", err)
	}
	return nil
}

func (d *Driver) quickCheckLinux(ctx context.Context, spawn outerSpawn, sh *scopedHome, addDir string, closed []string) error {
	limits := []selfcheck.Limit{selfcheck.Environment}
	switch spawn.wrapper {
	case outerWrapperLinuxView:
		limits = append(limits, selfcheck.Files, selfcheck.Writes)
	case outerWrapperLinuxBwrap:
	case outerWrapperNone, outerWrapperDarwinJob, outerWrapperDarwinSeatbelt:
		return nil
	}
	results := outerfence.ResultsDir(d.cfg.Getenv, d.cfg.RealHome)
	q := outerfence.QuickCheck{Results: results, Hire: !d.cfg.Ask}
	hidden, _ := repositoryPrograms(addDir)
	hidden = append(hidden, closed...)
	for _, path := range sh.hidden {
		if !slices.ContainsFunc(spawn.view.Writable, func(dir string) bool { return strings.HasPrefix(path, dir+"/") }) &&
			(spawn.wrapper == outerWrapperLinuxView || slices.Contains(spawn.bwrapHidden, path)) {
			hidden = append(hidden, path)
		}
	}
	for _, path := range hidden {
		q.Extra = append(q.Extra, outerfence.HiddenStep(path)...)
	}
	if err := q.Bwrap(ctx, spawn.Path, spawn.Args, addDir, limits...); err != nil {
		return fmt.Errorf("gemini: %w", err)
	}
	return nil
}

// Not allowNonWorkspaceAccess: with it, commands on Linux cannot write (docs/adr/0020).
const anyReadRule = "read_file(/)"

const agyReadsMeasuredWindows = "1.6.4"

func (d *Driver) agyCanLimit() bool {
	return tmpdirPlatform == "windows" && d.cfg.WorkspaceWrite && agyReadsMeasuredWindows == agyVersionMeasuredWindows
}

func (d *Driver) verifyAgyLimit(verdict fenceVerdict) fenceVerdict {
	switch {
	case !d.agyLimit:
		return verdict
	case !verdict.Verified:
		return fenceVerdict{Reason: "the read limit is not in place: " + verdict.Reason, HardRefuse: true}
	case !d.checked() && !d.standIn && CheckAgyVersion(d.lastSeatVersion).Installed != agyReadsMeasuredWindows:
		return fenceVerdict{Reason: "the read limit was tested on agy " + agyReadsMeasuredWindows + " only", HardRefuse: true}
	}
	return verdict
}

func (d *Driver) walled() bool { return d.jobFence || d.viewLimit }

func (d *Driver) OpensBuildReads() bool { return d.walled() }

func (d *Driver) wall(sh *scopedHome) error {
	sh.job, sh.walled = d.jobFence, d.walled()
	sh.signIns = nil
	places := []string{filepath.Join(sh.Root, keychainsRelDir)}
	for _, location := range authloc.LinkedFiles(authloc.SeatGemini, tmpdirPlatform, d.authLocationVersion()) {
		places = append(places, filepath.Join(sh.Root, filepath.FromSlash(location.Path)))
	}
	for _, place := range jobplaces.Existing(places) {
		sh.signIns = append(sh.signIns, place)
		if real, err := jobplaces.Resolve(place); err == nil && real != place {
			sh.signIns = append(sh.signIns, real)
		}
	}
	return sh.writeSettings()
}

const (
	viewReadScope = "the job's folder, the scoped HOME, agy's sign-in file, this machine's programs, /usr and /etc, and for a hire its .git folder and Go modules (peer's bubblewrap view)"
)

const openReadScope = "Commands can open files only in the job's folder, installed programs and system folders, and agy's file tool refuses other folders; every byte read is transmitted to the provider."

func windowsReadLimitedFS(fs fence.SlatProfile) fence.SlatProfile {
	if fs.Enforcement != fence.Enforced {
		return fs
	}
	fs.Mode = "worktree"
	fs.Summary = "Enforced: the agent can write only inside its engagement folder, and can open only files there, installed programs and system folders."
	fs.How = "agy --sandbox runs commands in a Windows app container that cannot open the user's other files; agy's own rules refuse other folders to its file tool, " +
		"and such a refusal ends the turn; measured on Windows with agy " + agyReadsMeasuredWindows
	return fs
}

func readLimitedFS(fs fence.SlatProfile, held string) fence.SlatProfile {
	fs.Mode = "worktree"
	if fs.Detail != nil && fs.Enforcement == fence.Enforced {
		fs.Detail = fence.Detail(strings.ReplaceAll(*fs.Detail, openReadScope,
			"File contents are readable only in "+held+"; every byte read is transmitted to the provider."))
	}
	return fs
}
