package driver

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/peer/seatstore"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

const CodeLimitCheckFailed = "limit_check_failed"

type KeptRunner interface {
	CheckProblem() *selfcheck.Problem
	UseKept() (version string, err error)
	Program() string
}

type KeptCopy struct {
	program string
	problem *selfcheck.Problem
	failed  string
	seat    string
	store   *seatstore.Store
	saving  chan error
	left    string
	stderr  io.Writer
}

type CheckedProgram struct {
	Install, Version string
	Program, Node    string
	FromSession      bool
	Results          string
	Getenv           func(string) string
	Stderr           io.Writer
}

func (k *KeptCopy) Program() string { return k.program }

func (k *KeptCopy) Command(name string, getenv func(string) string) string {
	return cmp.Or(k.program, seatpaths.Command(name, getenv))
}

func (k *KeptCopy) CheckProblem() *selfcheck.Problem { return k.problem }

func (k *KeptCopy) DropProblem() { k.problem = nil }

func (k *KeptCopy) Checked(seat string, p CheckedProgram, check func() error) error {
	k.problem, k.failed, k.seat, k.store, k.stderr, k.left = nil, p.Install, seat, keptStore(p), p.Stderr, ""
	keeps := k.program == "" && !p.FromSession && p.Install != "" && k.store != nil
	if keeps {
		k.warn(k.store.Seen(seat, p.Install))
		k.left = k.store.LeftBehind(seat)
	}
	err := check()
	if errors.As(err, &k.problem) {
		k.problem.Version = p.Version
	}
	if err != nil || !keeps {
		return err
	}
	store, saving := k.store, make(chan error, 1)
	k.saving = saving
	go func() {
		src, err := StoreSource(seat, p.Program, p.Node)
		if err == nil {
			err = store.KeepPassed(seat, p.Install, p.Version, src)
		}
		saving <- err
	}()
	return nil
}

func (k *KeptCopy) warn(err error) {
	if err != nil && k.stderr != nil {
		fmt.Fprintf(k.stderr, "peer: warning: could not keep a copy of %s to fall back on: %v\n", selfcheck.SeatName(k.seat), err)
	}
}

func keptStore(p CheckedProgram) *seatstore.Store {
	if p.Results == "" {
		return nil
	}
	paths, err := seatpaths.ConfigPath(p.Getenv, nil)
	if err != nil {
		return nil
	}
	return &seatstore.Store{Root: filepath.Join(filepath.Dir(p.Results), "seats"), OldCodex: seatstore.OldCodexRoot(p.Getenv), PathsFile: paths}
}

func (k *KeptCopy) FinishKeeping() {
	if k.saving != nil {
		err := <-k.saving
		k.warn(err)
		if err == nil && k.left != "" && k.stderr != nil {
			fmt.Fprintf(k.stderr, "peer: Codex's saved copy is now in %s, because XDG_DATA_HOME is set. `peer seat gc` deletes older ones in %s once they aren't needed\n", filepath.Join(k.store.Root, k.seat), k.left)
		}
		k.saving = nil
	}
}

func (k *KeptCopy) UseKept() (string, error) {
	if k.store == nil || k.program != "" {
		return "", seatstore.ErrNoKept
	}
	e, err := k.store.Kept(k.seat, k.failed)
	if err != nil {
		return "", err
	}
	if err := e.Verify(); err != nil {
		return "", err
	}
	k.program, k.problem = e.CommandPath(), nil
	return e.Version, nil
}

func LimitCheck(p *selfcheck.Problem, used string) *envelope.LimitCheck {
	return &envelope.LimitCheck{Verdict: p.Verdict.String(), Limit: string(p.Limit), InstalledVersion: p.Version, UsedVersion: used}
}

func MarkCheckFailed(env *envelope.Envelope, err error) *envelope.Envelope {
	var p *selfcheck.Problem
	if env != nil && env.Error != nil && errors.As(err, &p) {
		retry := p.Retryable()
		env.Error.Code, env.Error.Retryable, env.Error.ProviderNotStarted = CodeLimitCheckFailed, &retry, true
		env.LimitCheck = LimitCheck(p, "")
	}
	return env
}

func NoteCheckedVersion(c fence.Ceiling, tool, installed, tested string) fence.Ceiling {
	out := fence.Ceiling{}
	for slat, p := range c {
		if p.Enforcement != fence.Honor {
			detail := ""
			if p.Detail != nil {
				detail = *p.Detail + "; "
			}
			p.Detail = fence.Detail(fmt.Sprintf("%sthose measurements are of %s %s, and peer tests %s %s on this computer before a job starts", detail, tool, tested, tool, installed))
		}
		out[slat] = p
	}
	return out
}
