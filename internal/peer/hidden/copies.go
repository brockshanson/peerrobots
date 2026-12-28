package hidden

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

var privateHomes = PrivateHomes

var signInFiles = []string{"config.json", ".gemini/antigravity-cli/antigravity-oauth-token"}

func copies(home, goos string, getenv func(string) string) ([]string, error) {
	var out []string
	homes, err := privateHomes()
	if err != nil {
		return nil, err
	}
	if homes != os.TempDir() {
		out = append(out, homes)
	}
	sessions := filepath.Join(stateroot.FromEnv(getenv), "copilot-sessions")
	signedIn := holdsSignIn(filepath.Join(home, ".copilot", "config.json"))
	if signedIn && goos == "linux" {
		_ = os.MkdirAll(sessions, 0o700)
	}
	if signedIn || len(signInsIn(sessions, "")) > 0 {
		out = append(out, sessions)
	}
	return out, nil
}

func holdsSignIn(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	raw, err := os.ReadFile(path)
	return err != nil || filepath.Base(path) != "config.json" || bytes.Contains(raw, []byte(`"authTokens"`))
}

func signInsIn(dir, own string) []string {
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, entry := range entries {
		at := filepath.Join(dir, entry.Name())
		if own != "" && within(own, at) {
			continue
		}
		for _, name := range signInFiles {
			if file := filepath.Join(at, filepath.FromSlash(name)); holdsSignIn(file) {
				out = append(out, file)
			}
		}
	}
	return out
}

// Around is the list for a program whose own home is inside a hidden folder.
// It names the sign-ins beside that home, because the folder cannot be closed whole.
func (f Files) Around(own string) Files {
	real, err := seatfile.RealPath(own)
	if err != nil {
		real = own
	}
	var paths, beside []string
	for _, p := range f.Paths {
		switch {
		case !slices.Contains(f.copies, p):
			paths = append(paths, p)
		case within(own, p):
			beside = append(beside, signInsIn(p, own)...)
		case within(real, p):
			beside = append(beside, signInsIn(p, real)...)
		default:
			paths = append(paths, p)
		}
	}
	paths = append(paths, beside...)
	slices.SortFunc(paths, strings.Compare)
	f.Paths, f.copies = slices.Compact(paths), slices.Concat(f.copies, beside)
	return f
}
