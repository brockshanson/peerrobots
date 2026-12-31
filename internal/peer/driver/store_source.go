package driver

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/peerrobots/peerrobots/internal/peer/seatstore"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

// StoreSource says which files of an installed seat CLI the seat store must
// copy so that the copy runs the way PinNativeSeatExecutable, the Codex layout
// and the Copilot package run today. It applies the same shim refusals, so a
// command that could not be spawned cannot be stored either.
func StoreSource(seat, command, node string) (seatstore.Source, error) {
	if seat == "codex" {
		r, err := ResolveCodexSeatExecutable(command, nil)
		if err != nil {
			return seatstore.Source{}, err
		}
		if r.LayoutRoot != "" {
			return seatstore.Source{Dir: r.LayoutRoot, Command: r.LayoutExecutable}, nil
		}
		src, err := nativeSource(seat, r.Path)
		src.Beside = r.Beside
		return src, err
	}
	resolved, err := resolveSeatBinary(seat, command, nil, wsl.Current())
	if err != nil {
		return seatstore.Source{}, err
	}
	switch {
	case seat == "copilot" && (runtime.GOOS == "darwin" || runtime.GOOS == "linux" && NodeNeedsItsFolder(node)):
		resolved, err = NPMCopilotProgram(resolved, runtime.GOOS)
	case seat == "gemini":
		resolved, err = AgyProgram(resolved)
	}
	if err != nil {
		return seatstore.Source{}, &SeatBinaryError{Seat: seat, Path: command, Reason: SeatBinaryUnresolved, Err: err}
	}
	if seat == "copilot" && isNodePackageEntry(resolved) {
		root, err := packageRoot(resolved, "@github/copilot")
		if err != nil {
			return seatstore.Source{}, &SeatBinaryError{Seat: seat, Path: resolved, Reason: SeatBinaryPinFailed, Err: err}
		}
		rel, err := filepath.Rel(root, resolved)
		if err != nil {
			return seatstore.Source{}, err
		}
		interpreter := ResolveExecutable(node)
		if interpreter == "" {
			return seatstore.Source{}, &SeatBinaryError{Seat: seat, Path: resolved, Reason: SeatBinaryUnresolved, Err: errors.New("node was not found")}
		}
		if err := checkStorable("copilot node", interpreter); err != nil {
			return seatstore.Source{}, err
		}
		return seatstore.Source{Dir: root, Command: filepath.ToSlash(rel), Node: interpreter}, nil
	}
	return nativeSource(seat, resolved)
}

func nativeSource(seat, path string) (seatstore.Source, error) {
	if bundle, rel, ok := macOSAppBundle(path, runtime.GOOS); ok {
		return seatstore.Source{Dir: bundle, Command: rel}, checkStorable(seat, path)
	}
	return seatstore.Source{File: path}, checkStorable(seat, path)
}

func checkStorable(seat, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return &SeatBinaryError{Seat: seat, Path: path, Reason: SeatBinaryUnresolved, Err: err}
	}
	defer f.Close()
	if isCredentialShim(path, f) {
		return &SeatBinaryError{Seat: seat, Path: path, Reason: SeatBinaryShim}
	}
	if !isNativeExecutable(f) {
		return &SeatBinaryError{Seat: seat, Path: path, Reason: SeatBinaryNotNative}
	}
	return nil
}

func packageRoot(entry, name string) (string, error) {
	for dir := filepath.Dir(entry); ; dir = filepath.Dir(dir) {
		if raw, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
			var pkg struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(raw, &pkg) == nil && pkg.Name == name {
				return dir, nil
			}
		}
		if dir == filepath.Dir(dir) {
			return "", fmt.Errorf("%s is not inside an installed %s package", entry, name)
		}
	}
}
