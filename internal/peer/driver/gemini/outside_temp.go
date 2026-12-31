package gemini

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"runtime"

	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

// OutsideTemp is where Gemini's folder goes when root is in a macOS temporary folder, which agy's sandbox lets every command write. Its own folder can't be there, because peer closes that place.
func OutsideTemp(root string, getenv func(string) string) string {
	return outsideTemp(runtime.GOOS, root, getenv)
}

func outsideTemp(goos, root string, getenv func(string) string) string {
	abs, err := filepath.Abs(root)
	home := getenv("HOME")
	if err != nil || stateroot.Chosen(getenv) || home == "" || tempDirHolding(goos, abs) == "" || tempDirHolding(goos, home) != "" {
		return root
	}
	project := sha256.Sum256([]byte(realFolder(filepath.Dir(abs))))
	return filepath.Join(home, ".peerrobots", "temporary", fmt.Sprintf("%x", project[:6]), filepath.Base(abs))
}

func realFolder(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	if parent := filepath.Dir(dir); parent != dir {
		return filepath.Join(realFolder(parent), filepath.Base(dir))
	}
	return dir
}
