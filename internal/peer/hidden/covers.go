package hidden

import (
	"path/filepath"
	"slices"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

// Cover is a folder to hide on Linux, because saving SignIn by rename takes a mount off that file (docs/adr/0019).
type Cover struct{ Folder, SignIn string }

type Coverer interface{ HidesWithMounts() bool }

func coversFor(list []string, home string, getenv func(string) string) []Cover {
	var out []Cover
	for _, at := range []struct{ env, usual, file string }{
		{"CLAUDE_CONFIG_DIR", ".claude", ".credentials.json"},
		{"COPILOT_HOME", ".copilot", "config.json"},
		{"", ".gemini/antigravity-cli", "antigravity-oauth-token"},
	} {
		dirs := []string{filepath.Join(home, filepath.FromSlash(at.usual))}
		if at.env != "" && filepath.IsAbs(getenv(at.env)) {
			dirs = append(dirs, filepath.Clean(getenv(at.env)))
		}
		for _, dir := range dirs {
			signIn := filepath.Join(dir, at.file)
			real, err := seatfile.RealPath(dir)
			if err == nil && slices.Contains(list, signIn) && !within(home, dir) && !within(home, real) {
				out = append(out, Cover{real, signIn})
			}
		}
	}
	return out
}

func (f Files) Covered() Files {
	f.Paths = slices.Clone(f.Paths)
	for _, c := range f.covers {
		f.Paths = append(f.Paths, c.Folder)
	}
	f.Paths = Outermost(f.Paths)
	return f
}

// Outermost drops paths inside another one: bwrap cannot mount over a file that it covered.
func Outermost(paths []string) []string {
	var out []string
	for _, p := range paths {
		if !slices.ContainsFunc(paths, func(dir string) bool { return !same(p, dir) && within(p, dir) }) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (f Files) CoverOver(dir string) (Cover, bool) {
	for _, c := range f.covers {
		if (Files{Paths: []string{c.Folder}}).Holds(dir) != "" {
			return c, true
		}
	}
	return Cover{}, false
}
