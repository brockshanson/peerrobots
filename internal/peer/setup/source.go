package setup

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	peerrobots "github.com/peerrobots/peerrobots"
	"github.com/peerrobots/peerrobots/internal/peer/buildinfo"
)

// PayloadEnvVar overrides plugin payload resolution.
const PayloadEnvVar = "PEER_PLUGIN_PAYLOAD"

// CodexTreeEnvVar overrides Codex marketplace tree resolution.
const CodexTreeEnvVar = "PEER_CODEX_TREE"

const (
	payloadRelPath   = "plugin/payload"
	codexTreeRelPath = "integrations/codex"
)

// TreeSource is one resolved tree plus the answer to "where did this come
// from", in a form an operator can read months later.
//
// ORIGIN IS NOT DECORATION. A receipt exists so a person
// can tell "installed from the shipped binary" from "installed from
// somebody's working copy" — the difference between a reproducible install
// and one nobody can account for. A detail line naming a path that no
// longer exists, or naming nothing at all, answers neither.
type TreeSource struct {
	// FS is the tree, rooted at the tree's own directory.
	FS fs.FS

	// Dir is the checkout path this came from, or "" when it came from
	// the embedded copy. Callers that must hand a real path to something
	// else check this; callers that only read files should use FS.
	Dir string

	// Origin is the human-facing provenance phrase, e.g.
	// "/home/x/peerrobots/plugin/payload" or
	// "this peer-setup binary's embedded copy (v1.4.0, 9a1c3f2)".
	Origin string
}

// Embedded reports whether this tree came from the binary itself.
func (t TreeSource) Embedded() bool { return t.Dir == "" }

// ResolvePayloadSource finds the host-neutral plugin payload.
func ResolvePayloadSource(env Env, explicit string) (TreeSource, error) {
	return resolveTree(env, explicit, PayloadEnvVar, payloadRelPath, "plugin payload", "--payload", peerrobots.PayloadFS)
}

// ResolveCodexTreeSource finds the checked-in Codex marketplace tree.
func ResolveCodexTreeSource(env Env, explicit string) (TreeSource, error) {
	return resolveTree(env, explicit, CodexTreeEnvVar, codexTreeRelPath, "Codex marketplace tree", "--codex-tree", peerrobots.CodexTreeFS)
}

func resolveTree(env Env, explicit, envVar, relPath, what, flag string, embedded func() fs.FS) (TreeSource, error) {
	env = env.withDefaults()

	if explicit != "" {
		if err := mustBeDir(explicit); err != nil {
			return TreeSource{}, fmt.Errorf(
				"setup: %s at %s (from %s): %w. Point %s at a directory that exists, unset it to use $%s, or drop both to install from the copy embedded in this peer-setup binary",
				what, explicit, flag, err, flag, envVar)
		}
		return diskSource(explicit), nil
	}
	if v := env.Getenv(envVar); v != "" {
		if err := mustBeDir(v); err != nil {
			return TreeSource{}, fmt.Errorf(
				"setup: %s from $%s (%s): %w. Fix or unset $%s, pass %s <dir>, or drop both to install from the copy embedded in this peer-setup binary",
				what, envVar, v, err, envVar, flag)
		}
		return diskSource(v), nil
	}
	if root, ok := findCheckoutRoot(relPath); ok {
		return diskSource(filepath.Join(root, relPath)), nil
	}
	return TreeSource{FS: embedded(), Origin: embeddedOrigin()}, nil
}

func diskSource(dir string) TreeSource {
	return TreeSource{FS: os.DirFS(dir), Dir: dir, Origin: dir}
}

func embeddedOrigin() string {
	if !buildinfo.Stamped() {
		return "this peer-setup binary's embedded copy (unstamped development build)"
	}
	commit := buildinfo.Commit
	if len(commit) > 7 {
		commit = commit[:7]
	}
	dirty := ""
	if buildinfo.DirtyBuild() {
		dirty = ", dirty"
	}
	return fmt.Sprintf("this peer-setup binary's embedded copy (%s, %s%s)", buildinfo.Version, commit, dirty)
}

func mustBeDir(p string) error {
	info, err := os.Stat(p)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("not a directory")
	}
	return nil
}

// findCheckoutRoot walks up from the working directory looking for a
// directory that contains both go.mod and relPath. Both conditions
// matter: go.mod alone would match any Go project the operator happens to
// be standing in, and relPath alone would match a stray directory of the
// same name.
func findCheckoutRoot(relPath string) (string, bool) {
	dir, err := os.Getwd()
	if err != nil {
		return "", false
	}
	ceilings := map[string]bool{}
	for _, ceiling := range filepath.SplitList(os.Getenv("GIT_CEILING_DIRECTORIES")) {
		if ceiling != "" {
			ceilings[filepath.Clean(ceiling)] = true
		}
	}
	for {
		// Honor Git's repository-search boundary: finding an ancestor checkout would cross the caller's custody boundary.
		if ceilings[dir] {
			return "", false
		}
		if fileExists(filepath.Join(dir, "go.mod")) && dirExists(filepath.Join(dir, relPath)) {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
