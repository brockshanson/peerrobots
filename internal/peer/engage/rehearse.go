package engage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

func RehearseChecks(ctx context.Context, getenv func(string) string, verb string, launcher driver.Launcher, model string) (held []selfcheck.Limit, note string, err error) {
	rules, err := loadLaunchRules(getenv, nil)
	if err != nil {
		return nil, "", err
	}
	rules.startInOwnFence(launcher)
	if verb == "ask" {
		rules.startWithProject(launcher, launchRequest(verb))
	} else {
		rules.startWithBuild(launcher, launchRequest(verb))
	}
	rules.apply(verb, launcher)
	granted, err := launcher.Fence(launchRequest(verb))
	if err != nil {
		return nil, "", err
	}
	base := filepath.Join(stateroot.FromEnv(getenv), "fence-rehearsal")
	if launcher.Seat() == "gemini" {
		base = gemini.OutsideTemp(base, getenv)
	}
	if err := stateroot.MkdirAll(base, 0o700); err != nil {
		return nil, "", err
	}
	root, err := os.MkdirTemp(base, "doctor-")
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = os.RemoveAll(root) }()
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return nil, "", err
	}
	work, read := filepath.Join(root, "work"), filepath.Join(root, "project")
	for _, dir := range []string{work, read} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return nil, "", err
		}
	}
	e := &driver.Engagement{EngagementID: "eng_" + filepath.Base(root), Turn: 1, Workdir: &work, ModelRequested: model, Fence: granted, OwnScratch: verb == "ask"}
	if verb == "hire" {
		if out, err := seatfile.GitAt(ctx, filepath.Join(work, ".git"), "--work-tree="+work, "init", "-q").CombinedOutput(); err != nil {
			return nil, "", fmt.Errorf("make a test folder: %w: %s", err, out)
		}
	} else if opener, ok := launcher.(driver.ProjectOpener); rules.readLimit(verb) == role.ReadProject || rules.policy["read"] == "anything" && ok && rules.readLimit(verb) == "" && opener.OpenProject() {
		place := project.Place{Dir: read}
		e.Project = &project.View{Place: place, Found: place}
	}
	ctx, rehearsal := selfcheck.Rehearse(ctx)
	env, err := launcher.Invoke(ctx, e, "peer runs only its checks")
	held, reached, problem := rehearsal.Result()
	switch {
	case problem != nil && !reached:
		problem.Seat = string(launcher.Seat())
		if who, ok := launcher.(driver.SeatIdentityProvider); ok && who.SeatIdentity().Version != nil {
			problem.Version = *who.SeatIdentity().Version
		}
		return nil, "", problem
	case reached:
		if rules.readLimit(verb) == "" && !ownFolderOnly(launcher) {
			held = slices.DeleteFunc(held, func(l selfcheck.Limit) bool { return l == selfcheck.Files })
		}
		return held, rehearsal.Note(), nil
	case err != nil:
		return nil, "", err
	case env != nil && env.Error != nil:
		return nil, "", errors.New(env.Error.Message)
	}
	return nil, "", errors.New("the agent ended before peer could check it")
}

func ownFolderOnly(launcher driver.Launcher) bool {
	own, ok := launcher.(interface{ ReadsOnlyOwnFolder() bool })
	return ok && own.ReadsOnlyOwnFolder()
}
