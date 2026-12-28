//go:build !windows

package sitepipe

import (
	"errors"
	"io"
	"os"
)

const codexFlagsFile = "/<session-flags>/config.toml"

var errOnlyWindows = errors.New("only a Windows job needs a helper")

type Job struct{ hook string }

func Open(Config) (*Job, error) { return nil, errOnlyWindows }

func (*Job) Folder() string { return "" }

func (*Job) Admit(int) error { return nil }

func (*Job) Close() {}

func (j *Job) hookCommand(string) (string, error) { return j.hook, nil }

func openLocal(io.Writer, string, string) error { return errOnlyWindows }

func carryFor(*os.File, string, string) error { return errOnlyWindows }

func announce(string) error { return nil }

func (*Job) HookRan() bool { return false }

func systemBuild() string { return "" }
