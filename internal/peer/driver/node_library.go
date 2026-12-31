package driver

import (
	"bytes"
	"context"
	"debug/elf"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envallow"
)

const loaderError = "error while loading shared libraries: "

const besideProgram = "$ORIGIN"

func librariesBeside(program string) (dirs, needed []string) {
	f, err := elf.Open(program)
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	for _, tag := range []elf.DynTag{elf.DT_RPATH, elf.DT_RUNPATH} {
		lists, _ := f.DynString(tag)
		for _, dir := range strings.Split(strings.Join(lists, ":"), ":") {
			if strings.Contains(dir, besideProgram) {
				dirs = append(dirs, strings.ReplaceAll(dir, besideProgram, filepath.Dir(program)))
			}
		}
	}
	needed, _ = f.DynString(elf.DT_NEEDED)
	return dirs, needed
}

// NodeNeedsItsFolder says whether the Node that command finds keeps a library beside it, as conda's does. A copy of that Node can't start.
func NodeNeedsItsFolder(command string) bool {
	node := ResolveExecutable(command)
	dirs, needed := librariesBeside(node)
	return node != "" && slices.ContainsFunc(dirs, func(dir string) bool {
		return slices.ContainsFunc(needed, func(name string) bool {
			_, err := os.Stat(filepath.Join(dir, name))
			return err == nil
		})
	})
}

func missingLibrary(program string) error {
	if dirs, _ := librariesBeside(program); len(dirs) == 0 {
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
