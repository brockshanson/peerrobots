package driver

import (
	"bytes"
	"context"
	"debug/elf"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envallow"
)

const loaderError = "error while loading shared libraries: "

func missingLibrary(program string) error {
	f, err := elf.Open(program)
	if err != nil {
		return nil
	}
	defer f.Close()
	rpath, _ := f.DynString(elf.DT_RPATH)
	runpath, _ := f.DynString(elf.DT_RUNPATH)
	if !strings.Contains(strings.Join(append(rpath, runpath...), ":"), "$ORIGIN") {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), launcherWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "--version")
	cmd.Env = envallow.VersionProbe(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr, cmd.WaitDelay = &stderr, time.Second
	if cmd.Run() == nil {
		return nil
	}
	if _, why, ok := strings.Cut(stderr.String(), loaderError); ok {
		return errors.New(strings.TrimSpace(why))
	}
	return nil
}
