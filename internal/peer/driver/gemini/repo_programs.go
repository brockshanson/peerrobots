package gemini

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
)

// agy runs the hooks it finds up to the first .git outside its sandbox: ADR 0016, "Repository hooks".
const searchBoundary = "gitdir: /dev/null\n"

var defaultAddDir = os.Getwd

var (
	agyCustomizationRoots = []string{".agents", ".agent", "_agents", "_agent"}
	agyProgramEntries     = []string{
		"hooks.json", "plugins", "plugins.json", "mcp_config.json", "mcp.json", "sidecars", "sidecars.json",
	}
	agyPlainEntries = []string{"agents", "rules", "skills", "workflows"}
)

func (d *Driver) canHidePrograms() bool {
	return d.jobFence || runtime.GOOS == "linux" && linuxBwrapProber().OK
}

func (d *Driver) checkWorkspace(workspace string, ownScratch bool) error {
	if ownScratch {
		if err := writeSearchBoundary(workspace); err != nil {
			return fmt.Errorf("gemini: keep repository hooks away from agy: %w", err)
		}
	} else if isSearchBoundary(workspace) {
		return fmt.Errorf("%s has lost its link to the repository", workspace)
	}
	paths, verdict := repositoryPrograms(workspace)
	if verdict.Verified && !d.canHidePrograms() {
		verdict = d.refuseVisible(paths)
	}
	if !verdict.Verified {
		return errors.New(verdict.Reason)
	}
	return nil
}

func writeSearchBoundary(scratch string) error {
	if info, err := os.Lstat(scratch); err != nil || !info.IsDir() {
		return errors.Join(fmt.Errorf("%s is not the folder peer made", scratch), err)
	}
	path := filepath.Join(scratch, ".git")
	info, err := os.Lstat(path)
	if err == nil && (info.IsDir() || info.Mode().IsRegular() && isSearchBoundary(scratch)) {
		return nil
	}
	if err == nil {
		err = os.Remove(path)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(searchBoundary)
	return errors.Join(err, f.Close())
}

func isSearchBoundary(workspace string) bool {
	blob, err := os.ReadFile(filepath.Join(workspace, ".git"))
	return err == nil && string(blob) == searchBoundary
}

func refusePrograms(format string, args ...any) fenceVerdict {
	return fenceVerdict{Reason: fmt.Sprintf(format, args...), HardRefuse: true}
}

func repositoryPrograms(workspace string) ([]string, fenceVerdict) {
	if !endsAgySearch(filepath.Join(workspace, ".git")) {
		return nil, refusePrograms("%s has no usable .git, so agy could run hooks from the folders above it", workspace)
	}
	real, err := jobplaces.Resolve(workspace)
	if err != nil {
		return nil, refusePrograms("cannot check the project for hooks: %v", err)
	}
	top, err := os.ReadDir(real)
	if err != nil {
		return nil, refusePrograms("cannot check the project for hooks: %v", err)
	}
	var hide []string
	for _, folder := range top {
		root := folder.Name()
		if !slices.ContainsFunc(agyCustomizationRoots, func(known string) bool { return strings.EqualFold(known, root) }) {
			continue
		}
		if !slices.Contains(agyCustomizationRoots, root) {
			return nil, refusePrograms("the project has %s, which Gemini could read as one of its own folders; rename it to lower case and commit, or use another seat", root)
		}
		entries, err := os.ReadDir(filepath.Join(real, root))
		if errors.Is(err, syscall.ENOTDIR) || errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, refusePrograms("cannot check %s for hooks: %v", root, err)
		}
		for _, entry := range entries {
			if slices.Contains(agyPlainEntries, entry.Name()) {
				continue
			}
			name := root + "/" + entry.Name()
			if folder.Type()&fs.ModeSymlink != 0 {
				return nil, refusePrograms("the project has %s behind a link, and Gemini could run programs from it outside the sandbox; "+
					"replace the link %s with a folder and commit, or use another seat", name, root)
			}
			if err := checkPlainTree(real, name); err != nil {
				return nil, refusePrograms("%v", err)
			}
			hide = append(hide, filepath.Join(real, root, entry.Name()))
		}
	}
	return hide, fenceVerdict{Verified: true}
}

func checkPlainTree(workspace, name string) error {
	return filepath.WalkDir(filepath.Join(workspace, name), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("cannot check %s for hooks: %w", name, err)
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("cannot check %s for hooks: %w", name, err)
		}
		if info.IsDir() || info.Mode().IsRegular() && !sharesItsFile(info) {
			return nil
		}
		if below, err := filepath.Rel(workspace, path); err == nil {
			path = filepath.ToSlash(below)
		}
		return fmt.Errorf("the project has %s, which is a link or not a plain file, and Gemini could run programs from it outside the sandbox; "+
			"remove it and commit, or use another seat", path)
	})
}

func knownPrograms(paths []string) []string {
	var names []string
	for _, p := range paths {
		if slices.Contains(agyProgramEntries, filepath.Base(p)) {
			names = append(names, filepath.Base(filepath.Dir(p))+"/"+filepath.Base(p))
		}
	}
	return names
}

func (d *Driver) refuseVisible(paths []string) fenceVerdict {
	names := knownPrograms(paths)
	if len(names) > 0 && (d.CanLimitReads() || d.CanLimitJobReads()) {
		return refusePrograms("the project has %s, and Gemini can run programs from it outside the sandbox; "+
			"add \"read: worktree\" to the job's role and Gemini will ignore it, or use another seat", names[0])
	}
	if len(names) > 0 {
		return refusePrograms("the project has %s, and Gemini can run programs from it outside the sandbox; "+
			"remove it and commit, or use another seat", names[0])
	}
	return fenceVerdict{Verified: true}
}

func maskPrograms(spawn outerSpawn, workspace string) outerSpawn {
	end := slices.Index(spawn.Args, "--")
	if spawn.wrapper != outerWrapperLinuxBwrap || end < 0 {
		return spawn
	}
	paths, _ := repositoryPrograms(workspace)
	spawn.Args = slices.Insert(slices.Clone(spawn.Args), end, outerfence.MaskMounts(paths)...)
	return spawn
}

func (d *Driver) verifyProgramsHidden(workspace string, spawn outerSpawn) fenceVerdict {
	paths, verdict := repositoryPrograms(workspace)
	if !verdict.Verified {
		return verdict
	}
	names := knownPrograms(paths)
	switch spawn.wrapper {
	case outerWrapperDarwinJob:
	case outerWrapperLinuxBwrap, outerWrapperLinuxView:
		if !containsSeq(spawn.Args, outerfence.MaskMounts(paths)...) {
			return refusePrograms("the project's Gemini hooks changed while peer was starting; run it again")
		}
	default:
		return d.refuseVisible(paths)
	}
	if len(names) > 0 {
		fmt.Fprintf(d.cfg.Stderr, "peer: gemini will ignore this project's %s\n", strings.Join(names, ", "))
	}
	return verdict
}

func endsAgySearch(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if info.IsDir() {
		info, err = os.Lstat(filepath.Join(path, "HEAD"))
	}
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}
