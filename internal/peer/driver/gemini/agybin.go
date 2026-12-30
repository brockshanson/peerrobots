package gemini

import (
	"context"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

const agyBinEnv = "PEER_AGY_BIN"

const frozenAgyPrefix = "peer-agy-frozen-"

type agySource string

const (
	agySourceEnv   agySource = "env"
	agySourcePath  agySource = "path"
	agySourceSetup agySource = "setup"
	agySourceStore agySource = "store"
)

type fileIdentity struct {
	Dev     uint64
	Ino     uint64
	Size    int64
	ModTime int64 // UnixNano
}

type agyBinary struct {
	Path string
	// identityPath is the file a self-update rewrites: Path itself, or for a
	// windows npm shim the script it runs.
	identityPath string
	Identity     fileIdentity
	Source       agySource
	wantSHA      string
}

func (b agyBinary) resolved() bool { return b.Path != "" }

func (b agyBinary) spawnPath() string {
	if b.Path == "" {
		return "agy"
	}
	return b.Path
}

var errAgyBinEnv = errors.New(agyBinEnv + " is set but unusable")

var agyLookPath = exec.LookPath

var agyWSLInfo = wsl.Current

func resolveAgy(getenv func(string) string) (agyBinary, error) {
	return resolveAgyWith(getenv, agyLookPath)
}

func resolveAgyWith(getenv func(string) string, lookPath func(string) (string, error)) (agyBinary, error) {
	if lookPath == nil {
		lookPath = agyLookPath
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	if v := getenv(agyBinEnv); v != "" {
		if !filepath.IsAbs(v) {
			return agyBinary{}, fmt.Errorf("%w: %s is not an absolute path", errAgyBinEnv, agyBinEnv)
		}
		b, err := bindAgyPath(v, agySourceEnv)
		if err != nil {
			var refusal *driver.SeatBinaryError
			if errors.As(err, &refusal) {
				return agyBinary{}, err
			}
			return agyBinary{}, fmt.Errorf("%w: %s does not name an executable file (%s)", errAgyBinEnv, agyBinEnv, statReason(err))
		}
		return b.checkStored(v)
	}
	if p := seatpaths.Stored("agy", getenv); p != "" {
		b, err := bindAgyPath(p, agySourceStore)
		if err != nil {
			var refusal *driver.SeatBinaryError
			if errors.As(err, &refusal) {
				return agyBinary{}, err
			}
			return agyBinary{}, &driver.SeatBinaryError{Seat: "gemini", Path: p, Reason: driver.SeatBinaryStoredChanged, Err: errors.New(statReason(err))}
		}
		return b.checkStored(p)
	}
	if p := seatpaths.Saved("agy", getenv); p != "" {
		if b, err := bindAgyPath(p, agySourceSetup); err == nil {
			return b, nil
		} else {
			var refusal *driver.SeatBinaryError
			if errors.As(err, &refusal) {
				return agyBinary{}, err
			}
		}
	}
	p, err := lookPath("agy")
	if err != nil {
		return agyBinary{Source: agySourcePath}, nil
	}
	b, err := bindAgyPath(p, agySourcePath)
	if err != nil {
		var refusal *driver.SeatBinaryError
		if errors.As(err, &refusal) {
			return agyBinary{}, err
		}
		return agyBinary{Source: agySourcePath}, nil
	}
	return b, nil
}

func (b agyBinary) checkStored(command string) (agyBinary, error) {
	_, want, err := driver.StoredSeat("gemini", command, b.Path)
	if err != nil {
		return agyBinary{}, err
	}
	b.wantSHA = want
	return b, nil
}

func statReason(err error) string {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "no such file"
	case errors.Is(err, os.ErrPermission):
		return "permission denied"
	case errors.Is(err, errNotExecutable):
		return "not an executable regular file"
	default:
		return "cannot be read"
	}
}

var errNotExecutable = errors.New("not an executable regular file")
var errAgyChanged = errors.New("agy binary changed")

type agyChangedError struct{ message string }

func (e agyChangedError) Error() string { return e.message }
func (e agyChangedError) Unwrap() error { return errAgyChanged }

func bindAgyPath(p string, src agySource) (agyBinary, error) {
	return bindAgyPathForWSL(p, src, agyWSLInfo())
}

func bindAgyPathForWSL(p string, src agySource, wslInfo wsl.Info) (agyBinary, error) {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return agyBinary{}, err
	}
	if real, err = filepath.Abs(real); err != nil {
		return agyBinary{}, err
	}
	if err := driver.RefuseWindowsSideSeatBinary("gemini", real, wslInfo); err != nil {
		return agyBinary{}, err
	}
	if real, err = driver.AgyProgram(real); err != nil {
		return agyBinary{}, err
	}
	fi, err := os.Stat(real)
	if err != nil {
		return agyBinary{}, err
	}
	if !fi.Mode().IsRegular() || (runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 == 0) {
		return agyBinary{}, errNotExecutable
	}
	idPath := real
	if runtime.GOOS == "windows" {
		r, err := winshim.ResolvePath(real)
		if err != nil {
			return agyBinary{}, err
		}
		if r.Shim != "" && len(r.Args) > 0 {
			idPath = r.Args[0]
		}
	}
	id, err := statIdentity(idPath)
	if err != nil {
		return agyBinary{}, err
	}
	return agyBinary{Path: real, identityPath: idPath, Identity: id, Source: src}, nil
}

func (b agyBinary) currentIdentity() (fileIdentity, bool) {
	id, err := statIdentity(b.identityPath)
	return id, err == nil
}

func (b agyBinary) checkUnchanged() error {
	if !b.resolved() {
		return nil
	}
	now, ok := b.currentIdentity()
	if ok && now == b.Identity {
		return nil
	}
	return agyChangedError{message: fmt.Sprintf(
		"gemini: agy at %s changed after its fence was derived (was %s); re-run to re-derive the fence against the binary that will run",
		b.Path, b.Identity.describe())}
}

type frozenAgy struct {
	binary  agyBinary
	pin     agyfreeze.Pin
	inPlace bool
}

func freezeAgyBinary(source agyBinary) (frozenAgy, error) {
	if !source.resolved() {
		return frozenAgy{}, errors.New("gemini: agy was not resolved to an executable file; refusing to spawn a bare PATH command that cannot be frozen")
	}
	if err := source.checkUnchanged(); err != nil {
		return frozenAgy{}, err
	}
	if onlyRootCanReplace(source.Path) {
		return bindRootAgy(source)
	}
	pin, err := agyfreeze.StageAndFreeze(source.Path, frozenAgyPrefix, source.wantSHA)
	if errors.Is(err, agyfreeze.ErrSHAMismatch) {
		return frozenAgy{}, &driver.SeatBinaryError{Seat: "gemini", Path: source.Path, Reason: driver.SeatBinaryStoredChanged, Err: err}
	}
	if err != nil {
		return frozenAgy{}, fmt.Errorf("gemini: could not stage and attest a frozen agy copy; refusing to spawn: %w", err)
	}
	staged, err := bindAgyPath(pin.Path, source.Source)
	if err != nil {
		_ = agyfreeze.Teardown(pin)
		return frozenAgy{}, fmt.Errorf("gemini: frozen agy copy is not executable; refusing to spawn: %w", err)
	}
	frozen := frozenAgy{binary: staged, pin: pin}
	if copied, err := filepath.EvalSymlinks(pin.Path); err != nil || staged.Path != copied {
		_ = frozen.close()
		return frozenAgy{}, errors.New("gemini: agy became a script that starts another program while peer copied it; refusing to spawn")
	}
	if err := source.checkUnchanged(); err != nil {
		_ = frozen.close()
		return frozenAgy{}, fmt.Errorf("gemini: agy source changed while its frozen copy was staged; refusing to spawn: %w", err)
	}
	if err := frozen.verify(); err != nil {
		_ = frozen.close()
		return frozenAgy{}, err
	}
	return frozen, nil
}

func bindRootAgy(source agyBinary) (frozenAgy, error) {
	sha, err := agyfreeze.SHA256File(source.Path)
	if err != nil {
		return frozenAgy{}, fmt.Errorf("gemini: could not read agy to attest it; refusing to spawn: %w", err)
	}
	if source.wantSHA != "" && sha != source.wantSHA {
		return frozenAgy{}, &driver.SeatBinaryError{Seat: "gemini", Path: source.Path, Reason: driver.SeatBinaryStoredChanged, Err: agyfreeze.ErrSHAMismatch}
	}
	if err := source.checkUnchanged(); err != nil {
		return frozenAgy{}, err
	}
	return frozenAgy{binary: source, pin: agyfreeze.Pin{Path: source.Path, SHA: sha}, inPlace: true}, nil
}

func (f frozenAgy) verify() error {
	if f.pin.Path == "" {
		return nil
	}
	ok, actual, err := f.pin.Verify()
	if err != nil {
		return fmt.Errorf("gemini: cannot verify the frozen agy SHA-256; refusing to trust its spawn: %w", err)
	}
	if !ok {
		return fmt.Errorf("gemini: frozen agy SHA-256 changed (got %s, want %s); refusing to trust its spawn", actual, f.pin.SHA)
	}
	return nil
}

func (f frozenAgy) close() error {
	if f.pin.Path == "" || f.inPlace {
		return nil
	}
	return agyfreeze.Teardown(f.pin)
}

func (id fileIdentity) describe() string {
	return fmt.Sprintf("dev %d inode %d, %d bytes, mtime %d", id.Dev, id.Ino, id.Size, id.ModTime)
}

var (
	agyVersionMu    sync.Mutex
	agyVersionCache = map[agyVersionKey]string{}
)

type agyVersionKey struct {
	Path     string
	Identity fileIdentity
}

func probeBoundAgyVersion(b agyBinary) string {
	if !b.resolved() {
		return ""
	}
	key := agyVersionKey{Path: b.Path, Identity: b.Identity}
	agyVersionMu.Lock()
	v, ok := agyVersionCache[key]
	agyVersionMu.Unlock()
	if ok {
		return v
	}
	ctx, cancel := context.WithTimeout(context.Background(), detectAgyVersionTimeout)
	defer cancel()
	cmd := winshim.CommandContext(ctx, b.Path, "--version")
	cmd.Env = envallow.VersionProbe(os.Environ())
	cmd.Dir = envallow.ProbeDir(cmd.Path)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	v = normalizeAgyVersion(string(out))
	if v == "" {
		return ""
	}
	if err := b.checkUnchanged(); err != nil {
		return ""
	}
	agyVersionMu.Lock()
	agyVersionCache[key] = v
	agyVersionMu.Unlock()
	return v
}

func (b agyBinary) sourceClause() string {
	if b.Source == agySourceEnv {
		return "agy from " + agyBinEnv
	}
	if b.Source == agySourceStore {
		return "agy from the seat store"
	}
	if b.Source == agySourceSetup {
		return "agy from setup-recorded executable"
	}
	return "agy from PATH"
}

func (b agyBinary) sourceName() string {
	if b.Source == agySourceEnv {
		return agyBinEnv
	}
	if b.Source == agySourceStore {
		return "seat store"
	}
	if b.Source == agySourceSetup {
		return "setup-saved"
	}
	return "PATH"
}
