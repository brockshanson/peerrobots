package sitepipe

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/siteproxy"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type Job struct {
	program string
	pipe    *listener
	proxy   *siteproxy.Proxy
}

func Open(cfg Config) (*Job, error) {
	program, err := place(cfg)
	if err != nil {
		return nil, fmt.Errorf("prepare the copy of peer that commands start: %w", err)
	}
	pipe, err := listen(newPipeName(), cfg.Warn)
	if err != nil {
		return nil, fmt.Errorf("open this job's pipe: %w", err)
	}
	proxy, err := siteproxy.Start(siteproxy.Config{Hosts: cfg.Sites, Log: cfg.Log, Listener: pipe, Prepare: fetchRevocation})
	if err != nil {
		pipe.free()
		return nil, err
	}
	return &Job{program: program, pipe: pipe, proxy: proxy}, nil
}

func (j *Job) Folder() string { return filepath.Dir(j.program) }

func (j *Job) Admit(pid int) error { return j.pipe.admit(pid) }

func (j *Job) HookRan() bool { return j.pipe.used.Load() }

func (j *Job) Close() { _ = j.proxy.Close() }

var plainPath = regexp.MustCompile(`^[\w:\\.~-]+$`)

func (j *Job) hookCommand(seat string) (string, error) {
	path := j.program
	if !plainPath.MatchString(path) {
		short := make([]uint16, windows.MAX_PATH)
		long, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return "", err
		}
		if n, err := windows.GetShortPathName(long, &short[0], uint32(len(short))); err != nil || int(n) >= len(short) {
			return "", errors.Join(fmt.Errorf("find a short name for %s", path), err)
		}
		if path = windows.UTF16ToString(short); !plainPath.MatchString(path) {
			return "", fmt.Errorf("the folder %s has characters that a hook cannot carry", filepath.Dir(j.program))
		}
	}
	return strings.Join([]string{path, hookVerb, seat, strings.TrimPrefix(j.pipe.name, `\\.\pipe\`)}, " "), nil
}

func place(cfg Config) (string, error) {
	source := cfg.source
	if source == "" {
		var err error
		if source, err = os.Executable(); err != nil {
			return "", err
		}
	}
	want, err := os.ReadFile(source)
	if err != nil {
		return "", err
	}
	return placeProgram(cfg.Root, want, makeHelperFolder)
}

func makeHelperFolder(folder string) error {
	sa, err := security(folderRights, "OICI", "")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(folder)
	if err != nil {
		return err
	}
	if err := windows.CreateDirectory(name, sa); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	return nil
}

func systemBuild() string {
	v := windows.RtlGetVersion()
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return fmt.Sprint(v.BuildNumber)
	}
	defer k.Close()
	update, _, _ := k.GetIntegerValue("UBR")
	return fmt.Sprintf("%d.%d", v.BuildNumber, update)
}
