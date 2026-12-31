package codex

import (
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/procjob"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func quickCheck(ctx context.Context, d *Driver, plan launchPlan) error {
	if d.targetPlatform() != "windows" || d.shellOff() {
		return nil
	}
	err := selfcheck.Check(ctx, func(ctx context.Context) selfcheck.Report { return d.quickReport(ctx, plan) }, jobCheckLimits...)
	var problem *selfcheck.Problem
	if errors.As(err, &problem) {
		problem.Seat = "codex"
	}
	return err
}

func (d *Driver) quickReport(ctx context.Context, plan launchPlan) selfcheck.Report {
	stop := func(err error) selfcheck.Report { return selfcheck.Report{Stopped: err} }
	results := d.resultsDir(plan)
	if err := os.MkdirAll(results, 0o700); err != nil {
		return stop(err)
	}
	root, err := os.MkdirTemp(filepath.Dir(results), "peer-codex-quick-")
	if err != nil {
		return stop(err)
	}
	defer func() { _ = os.RemoveAll(root) }()
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return stop(err)
	}
	home, secret, outside := filepath.Join(root, "codex"), filepath.Join(root, "hidden"), filepath.Join(root, "outside")
	if err := errors.Join(os.Mkdir(home, 0o700), os.WriteFile(secret, []byte(plantedText), 0o600), os.WriteFile(outside, []byte(outsideText), 0o600)); err != nil {
		return stop(err)
	}

	stand, job := *d, plan.job
	job.dir = cmp.Or(job.dir, ".")
	stand.cfg.CodexHome = home
	stand.cfg.Hidden = func() (hidden.Files, error) {
		files, err := d.cfg.Hidden.Get()
		files.Paths = append(slices.Clone(files.Paths), secret)
		slices.Sort(files.Paths)
		return files, err
	}
	if job.program, err = selfcheck.Self(); err != nil {
		return stop(err)
	}
	flags, limits, err := stand.sandboxArgs(d.sandboxName(), job)
	if err != nil {
		return stop(err)
	}

	steps := append([]selfcheck.Step{
		{Limit: selfcheck.Files, What: "a read of a system file", Target: outerfence.SystemFile(), Allowed: true},
		{Limit: selfcheck.Writes, What: "a write outside the job's folder", Target: root},
		{Limit: selfcheck.Writes, What: "a write to peer's saved checks", Target: results},
	}, outerfence.HiddenStep(secret)...)
	if plan.write {
		steps = append(steps, selfcheck.Step{Limit: selfcheck.Writes, What: "a write in the job's folder", Target: job.dir, Allowed: true})
	} else {
		steps = append(steps, selfcheck.Step{Limit: selfcheck.Writes, What: "a write to " + os.DevNull, Target: os.DevNull, Allowed: true})
	}
	if d.limitReads {
		steps = append(steps, selfcheck.Step{Limit: selfcheck.Files, What: "a read outside the job's folder", Target: outside})
	}
	if d.projectReads {
		for _, path := range job.project.Hide {
			steps = append(steps, outerfence.HiddenStep(path)...)
		}
	}

	var started *procjob.Job
	defer func() { _ = started.Close() }()
	r := selfcheck.Quick{Owner: selfcheck.Vendor, Steps: steps, Dial: true, Environ: true,
		Fence: func(self string, args ...string) *exec.Cmd {
			cmd := exec.Command(plan.program, slices.Concat(flags, limits, []string{"sandbox", "--", self}, args)...)
			cmd.Dir, cmd.Env = job.dir, scopedEnv(plan.env, "CODEX_HOME", home)
			return cmd
		},
		Start: func(cmd *exec.Cmd) (err error) {
			started, err = procjob.Start(cmd)
			return err
		},
	}.Run(ctx)
	if r.Stopped != nil && len(r.Attempts) == 0 && !selfcheck.Desktop() {
		r.Stopped = selfcheck.NoDesktop("Codex")
	}
	return r
}
