package engage

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

func (r *launchRules) startWithProject(launcher driver.Launcher, request fence.Request) {
	if r.readLimit("ask") != "" || r.policy["read"] == "anything" {
		return
	}
	reader, ok := launcher.(driver.ProjectReader)
	if !ok {
		return
	}
	if reader.CanReadProject() {
		r.limit = role.ReadProject
		r.apply("ask", launcher)
		if granted, _ := launcher.Fence(request); granted[fence.SlatFS].Enforcement == fence.Enforced {
			if r.role != nil && r.role.Limits["read"] == "anything" {
				r.notes = append(r.notes, "role "+r.role.Name+" says read: anything, but only policy.yaml can widen what an ask reads; this one can read only the project")
			}
			return
		}
		r.limit = ""
	}
	if own, ok := launcher.(interface{ ReadsOnlyOwnFolder() bool }); ok && own.ReadsOnlyOwnFolder() {
		if _, _ = launcher.Fence(request); runsUntested(launcher) {
			r.notes = append(r.notes, "peer cannot open your project to it on this system, and has not tested on this version that it reads only this ask's own folder and what you attach, so it may read more")
			return
		}
		r.notes = append(r.notes, "it can read only this ask's own folder and what you attach, because peer cannot open your project to it on this system")
		return
	}
	note := "peer cannot keep this seat's reads inside your project here, so it can read files outside it"
	if r.workdir == "" {
		note += "; it starts in this ask's own folder and is not shown your project, so attach the files it needs"
	}
	r.notes = append(r.notes, note)
}

func (r *launchRules) openProject(opts AskOptions, launcher driver.Launcher) {
	getenv := budgetEnv(opts)
	view, err := findProject(opts, getenv)
	if err == nil {
		if place := r.hidden.Holds(view.Dir); place != "" {
			err = errors.New("it is inside " + place + ", which peer hides from every peer")
		}
	}
	if err != nil {
		r.limit = role.ReadWorktree
		r.notes = append(r.notes, "it can read only this ask's own folder and what you attach, not the current folder: "+err.Error())
		return
	}
	r.view, r.notes = view, append(r.notes, view.Notes...)
}

func findProject(opts AskOptions, getenv func(string) string) (*project.View, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if opts.ProjectDir != "" {
		cwd = opts.ProjectDir
	}
	name := "HOME"
	if runtime.GOOS == "windows" {
		name = "USERPROFILE"
	}
	home := getenv(name)
	if home == "" {
		if home, err = os.UserHomeDir(); err != nil {
			return nil, err
		}
	}
	place, err := project.Find(cwd, home)
	switch {
	case err != nil:
		return nil, err
	case opts.Workdir != "" && place == nil:
		place = &project.Place{Dir: opts.Workdir}
	case opts.Workdir != "":
		place.Dir = opts.Workdir
	case place == nil:
		return nil, errors.New("your home folder is inside it")
	}
	return lookAt(*place, getenv)
}

func lookAt(place project.Place, getenv func(string) string) (*project.View, error) {
	files, err := hidden.From(getenv)()
	if err != nil {
		return nil, err
	}
	view, err := project.Look(place, stateroot.FromEnv(getenv), append(files.Named(), files.Paths...)...)
	if err != nil {
		return nil, err
	}
	return &view, nil
}

func projectView(row *registry.Row, limit string, getenv func(string) string) (*project.View, error) {
	if limit != role.ReadProject {
		return nil, nil
	}
	if row.Project == nil {
		return nil, errors.New("this ask reads the project, and its record does not say which")
	}
	view, err := lookAt(*row.Project, getenv)
	if err != nil {
		return nil, fmt.Errorf("look for credentials in %s: %w", row.Project.Dir, err)
	}
	return view, nil
}

func (r launchRules) place() *project.Place {
	if r.view == nil {
		return nil
	}
	place := r.view.Found
	return &place
}

func projectPreamble(place *project.Place) string {
	if place == nil {
		return ""
	}
	return "The project is at " + strconv.Quote(place.Dir) + ". You may read it, not change it. Files that look like credentials are closed to you. If you can run commands, its Git history is open to them unless it holds a credential, so try `git log` before you say that it is closed.\n\n"
}
