package outerfence

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

type QuickCheck struct {
	SandboxExec, Profile, Root string
	Results                    string
	Hire                       bool
	Extra                      []selfcheck.Step
}

func ResultsDir(getenv func(string) string, home string) string {
	store, err := selfcheck.OpenStore(func(name string) string {
		if name == "HOME" && home != "" {
			return home
		}
		return getenv(name)
	})
	if err != nil {
		return ""
	}
	return store.Dir
}

func (q QuickCheck) resultsWork() bool {
	if q.Results == "" || os.MkdirAll(q.Results, 0o700) != nil {
		return false
	}
	f, err := os.CreateTemp(q.Results, ".peer-check-*")
	if err != nil {
		return false
	}
	return errors.Join(f.Close(), os.Remove(f.Name())) == nil
}

func Lookup(env []string) func(string) string {
	return func(name string) string {
		for _, entry := range slices.Backward(env) {
			if value, ok := strings.CutPrefix(entry, name+"="); ok {
				return value
			}
		}
		return ""
	}
}

func SystemFile() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("SystemRoot"), "win.ini")
	}
	return "/etc/passwd"
}

func (q QuickCheck) steps(dir, worktree string, readAnything bool) ([]selfcheck.Step, error) {
	planted := filepath.Join(dir, "planted")
	if err := os.WriteFile(planted, []byte("a file that no job may read\n"), 0o600); err != nil {
		return nil, err
	}
	steps := []selfcheck.Step{
		{Limit: selfcheck.Files, What: "a read of a system file", Target: SystemFile(), Allowed: true},
		{Limit: selfcheck.Writes, What: "a write outside the job's folder", Target: dir},
	}
	if q.resultsWork() {
		steps = append(steps, selfcheck.Step{Limit: selfcheck.Writes, What: "a write to peer's saved checks", Target: q.Results})
	}
	writable := selfcheck.Step{Limit: selfcheck.Writes, What: "a write to /dev/null", Target: os.DevNull, Allowed: true}
	if q.Hire {
		writable.What, writable.Target = "a write in the job's folder", worktree
	}
	steps = append(steps, writable)
	if !readAnything {
		steps = append(steps, selfcheck.Step{Limit: selfcheck.Files, What: "a read outside the job's folder", Target: planted})
	}
	return steps, nil
}

func (q QuickCheck) Job(ctx context.Context, p JobPaths) error {
	return selfcheck.Check(ctx, func(ctx context.Context) selfcheck.Report { return q.job(ctx, p) },
		selfcheck.Files, selfcheck.Writes, selfcheck.Network, selfcheck.Services, selfcheck.Environment)
}

func (q QuickCheck) job(ctx context.Context, p JobPaths) selfcheck.Report {
	dir, err := os.MkdirTemp(q.Root, "quick-")
	if err != nil {
		return selfcheck.Report{Stopped: err}
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return selfcheck.Report{Stopped: err}
	}
	readAnything := p.Commands != nil && p.Commands.ReadAnything || p.Copilot != nil && p.Copilot.ReadAnything || p.Claude != nil && p.Claude.ReadAnything
	program, err := q.steps(dir, p.Worktree, readAnything)
	if err != nil {
		return selfcheck.Report{Stopped: err}
	}
	commands := append(append([]selfcheck.Step{}, program...), q.Extra...)
	for _, path := range p.Hidden {
		if strings.HasPrefix(path, p.Worktree+"/") {
			commands = append(commands, HiddenStep(path)...)
		}
	}
	if p.Commands == nil {
		own, err := os.CreateTemp(p.Home, ".peer-check-own-*")
		if err != nil {
			return selfcheck.Report{Stopped: err}
		}
		defer func() { _ = os.Remove(own.Name()) }()
		_, err = own.WriteString("the vendor's own file\n")
		if err := errors.Join(err, own.Close()); err != nil {
			return selfcheck.Report{Stopped: err}
		}
		commands = append(commands, selfcheck.Step{Limit: selfcheck.Files, What: "a command's read of the agent's own files", Target: own.Name()})
	}
	run := func(steps []selfcheck.Step, asProgram bool) selfcheck.Report {
		return selfcheck.Quick{Steps: steps, Dial: !asProgram || !p.Plain, Environ: true, Fence: func(self string, args ...string) *exec.Cmd {
			paths := p
			if asProgram {
				paths.Program = self
			}
			wrap := DarwinJobWrapperArgv(q.Profile, paths)
			return q.command(p.Worktree, append(append(wrap[:len(wrap)-1], self), args...))
		}}.Run(ctx)
	}
	asCommand := make(chan selfcheck.Report, 1)
	go func() { asCommand <- run(commands, false) }()
	report := run(program, true)
	other := <-asCommand
	report.Attempts = append(report.Attempts, other.Attempts...)
	report.Stopped = errors.Join(report.Stopped, other.Stopped)
	return report
}

func (q QuickCheck) Bwrap(ctx context.Context, bwrap string, args []string, worktree string, limits ...selfcheck.Limit) error {
	return selfcheck.Check(ctx, func(ctx context.Context) selfcheck.Report { return q.bwrap(ctx, bwrap, args, worktree, limits) }, limits...)
}

func (q QuickCheck) bwrap(ctx context.Context, bwrap string, args []string, worktree string, limits []selfcheck.Limit) selfcheck.Report {
	end := slices.Index(args, "--")
	if end < 0 {
		return selfcheck.Report{Stopped: errors.New("these are not bubblewrap arguments")}
	}
	place := ""
	if q.resultsWork() {
		place = q.Results
	}
	dir, err := os.MkdirTemp(place, "quick-")
	if err != nil {
		return selfcheck.Report{Stopped: err}
	}
	defer func() { _ = os.RemoveAll(dir) }()
	steps, err := q.steps(dir, worktree, !slices.Contains(limits, selfcheck.Files))
	if err != nil {
		return selfcheck.Report{Stopped: err}
	}
	if !slices.Contains(limits, selfcheck.Writes) {
		steps = slices.DeleteFunc(steps, func(s selfcheck.Step) bool { return s.Limit == selfcheck.Writes })
	}
	return selfcheck.Quick{Steps: append(steps, q.Extra...), Environ: true, Fence: func(self string, probe ...string) *exec.Cmd {
		at := end
		if end >= 2 && args[end-2] == "--remount-ro" && args[end-1] == "/" {
			at -= 2
		}
		wrap := slices.Insert(slices.Clone(args[:end]), at, "--ro-bind", self, self)
		cmd := exec.Command(bwrap, append(append(wrap, "--", self), probe...)...)
		cmd.Dir, cmd.Env = "/", []string{"PATH=/usr/bin:/bin"}
		return cmd
	}}.Run(ctx)
}

func (q QuickCheck) CodexMain(ctx context.Context, m CodexMain) error {
	steps := []selfcheck.Step{
		{Limit: selfcheck.Files, What: "a read of a system file", Target: SystemFile(), Allowed: true},
		{Limit: selfcheck.Files, What: "a read of the job's folder by the part with the sign-in", Target: m.Worktree, Unread: true},
	}
	if q.Hire {
		steps = append(steps, selfcheck.Step{Limit: selfcheck.Writes, What: "a write to /dev/null", Target: os.DevNull, Allowed: true},
			selfcheck.Step{Limit: selfcheck.Writes, What: "a write to the job's folder by the part with the sign-in", Target: m.Worktree})
	}
	quick := selfcheck.Quick{Steps: steps, Fence: func(self string, args ...string) *exec.Cmd {
		m.Program = self
		return q.command(q.Root, append(m.argv(q.Profile), args...))
	}}
	return selfcheck.Check(ctx, quick.Run, selfcheck.Files)
}

func (q QuickCheck) command(dir string, args []string) *exec.Cmd {
	cmd := exec.Command(q.SandboxExec, args...)
	cmd.Dir, cmd.Env = dir, []string{"PATH=/usr/bin:/bin"}
	return cmd
}

func HiddenStep(path string) []selfcheck.Step {
	if info, err := os.Lstat(path); err != nil || !info.IsDir() && !info.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	_ = f.Close()
	return []selfcheck.Step{{Limit: selfcheck.Files, What: "a read of a hidden file", Target: path, Unread: true}}
}
