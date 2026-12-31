package gemini

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

var _ driver.ProjectReader = (*Driver)(nil)
var _ driver.ProjectOpener = (*Driver)(nil)

const projectSummary = "Enforced: the agent can write only inside its engagement folder, and can open only files there, the project, its git folder and Go modules, installed programs and system folders."

type opened struct {
	project, git, admin, cache string
	modules, closed, also      []string
	brief                      string
}

func (d *Driver) CanReadProject() bool {
	return d.cfg.Ask && tmpdirPlatform != "windows" && d.CanLimitReads()
}

func (d *Driver) ReadProject() bool {
	d.projectReads = d.CanReadProject() && d.LimitReads()
	return d.projectReads
}

func (d *Driver) OpenProject() bool {
	d.opensProject = d.cfg.Ask && tmpdirPlatform != "windows"
	return d.opensProject
}

// agy reads some characters in a rule as a pattern, which could open a second folder.
const patternCharacters = "*?[]{}\\\n\r"

func (d *Driver) openToFileTool(e *driver.Engagement) (o opened) {
	d.fileRule = ""
	switch {
	case !d.opensProject || d.walled() || e.Project == nil:
	case strings.ContainsAny(e.Project.Dir, patternCharacters):
		o.brief = "You cannot open the project, because your settings would misread its folder's name. If you need a file from it, say so."
	default:
		d.fileRule = "read_file(" + e.Project.Dir + ")"
		if tmpdirPlatform == "linux" {
			o.brief = "Commands cannot open the project. Read its files with your file tool."
		}
	}
	return o
}

func (d *Driver) viewScope() string {
	if d.projectReads {
		return "the project, its .git folder and Go modules, " + viewReadScope
	}
	return viewReadScope
}

func (d *Driver) open(e *driver.Engagement, workspace string) (opened, error) {
	switch {
	case !d.walled() || d.cfg.Ask && !d.projectReads:
		return d.openToFileTool(e), nil
	case !d.cfg.Ask:
		o := opened{cache: jobplaces.GoModules(d.cfg.Getenv)}
		o.git, o.admin = jobplaces.GitDirs(workspace)
		o.modules = jobplaces.ModuleFolders(o.cache, workspace, e.BaseCommit)
		o.also = e.ReadAlso
		return o, nil
	case e.Project == nil:
		return opened{}, errors.New("this ask reads the project, and peer did not say which")
	}
	own, err := jobplaces.Resolve(workspace)
	if err != nil {
		return opened{}, err
	}
	o := opened{git: e.Project.Git, cache: jobplaces.GoModules(d.cfg.Getenv)}
	if e.Project.Dir != own {
		o.project = e.Project.Dir
	}
	if o.git != "" && !within(e.Project.Dir, o.git) {
		if o.project != "" {
			seatfile.TrustGit(o.project)
		}
		if common, admin := jobplaces.GitDirs(e.Project.Dir); common == o.git {
			o.admin = admin
		}
	}
	o.modules = jobplaces.ProjectModules(o.cache, e.Project.GoSums)
	files, err := d.cfg.Hidden.Get()
	if err != nil {
		return opened{}, err
	}
	for _, p := range slices.Concat(e.Project.Hide, files.Paths) {
		inside := func(dir string) bool { return p != dir && within(dir, p) }
		if (within(e.Project.Dir, p) || within(o.git, p)) && !slices.ContainsFunc(e.Project.Hide, inside) && !slices.Contains(o.closed, p) {
			o.closed = append(o.closed, p)
		}
	}
	return o, nil
}

func within(dir, path string) bool {
	return dir != "" && (path == dir || strings.HasPrefix(path, dir+string(filepath.Separator)))
}

func movedProject(root string) string { return filepath.Join(root, "project") }

func (o opened) showIn(view *outerfence.LinuxView, own string) {
	if o.project != "" {
		view.ReadOnly = append(view.ReadOnly, o.project)
	}
	if o.git != "" && o.admin != "" {
		view.ReadOnly = append(view.ReadOnly, o.git)
	}
	for _, p := range o.plain() {
		if within(p, own) {
			view.Hidden = append(slices.Clone(view.Hidden), p)
		} else {
			view.Masked = append(view.Masked, p)
		}
	}
}

func (o opened) plain() []string {
	return slices.DeleteFunc(slices.Clone(o.closed), func(p string) bool {
		info, err := os.Lstat(p)
		return err != nil || info.Mode()&os.ModeSymlink != 0
	})
}

func (o opened) move(view *outerfence.LinuxView, from, to string) {
	view.Moved = append(view.Moved, outerfence.MovedPath{From: from, To: to})
	for _, p := range o.plain() {
		if within(from, p) {
			view.MovedHidden = append(view.MovedHidden, outerfence.MovedPath{From: p, To: to + strings.TrimPrefix(p, from)})
		}
	}
}

func (o opened) tell(brief string) string {
	if o.brief != "" {
		return o.brief + "\n\n" + brief
	}
	if root := movedRoot(); runtime.GOOS == "linux" && o.project != "" && root != "" {
		return "Commands see the project at " + strconv.Quote(movedProject(root)) + ". Tools that read files see it at its own path.\n\n" + brief
	}
	return brief
}
