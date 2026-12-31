package engage

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

const buildBrief = "You can read your worktree, its Git history, installed programs, package caches and this checkout's installed dependencies. " +
	"Every other file on this computer is closed to you, and looks missing or refused. If the task needs one, name its full path in your report instead of working around it.\n\n---\n\n"

func (r *launchRules) startWithBuild(launcher driver.Launcher, request fence.Request) {
	if r.readLimit("hire") != "" || r.policy["read"] == "anything" {
		return
	}
	if r.role != nil && r.role.Limits["read"] == "anything" {
		if !r.role.ByCaller {
			return
		}
		r.notes = append(r.notes, "role "+r.role.Name+" says read: anything, but an agent wrote it, and only policy.yaml or a role you saved can widen what a hire reads")
	}
	r.limit = role.ReadBuild
	r.apply("hire", launcher)
	if limitReads("hire", launcher, r.limit) {
		if granted, _ := launcher.Fence(request); granted[fence.SlatFS].Enforcement == fence.Enforced {
			return
		}
	}
	r.limit = ""
	r.notes = append(r.notes, "peer cannot keep this agent's reads to its worktree here, so it can read your other files too")
}

func (r launchRules) tellNotes(seat string, stderr io.Writer) {
	for _, note := range r.notes {
		fmt.Fprintf(stderr, "peer: %s: %s\n", seat, note)
	}
}

func buildPreamble(limit string) string {
	if limit != role.ReadBuild {
		return ""
	}
	return buildBrief
}

type buildReads struct {
	open               []string
	home, checkout     string
	workdir, policyDir string
	hidden             hidden.Files
	outputs, listed    []string
}

func openForBuild(e *driver.Engagement, limit, checkout string, getenv func(string) string, stderr io.Writer) (*buildReads, error) {
	if limit != role.ReadBuild || e.Workdir == nil {
		return &buildReads{}, nil
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	dir, err := role.Dir(getenv)
	if err != nil {
		return nil, err
	}
	asked, err := role.LoadHireReads(dir)
	if err != nil {
		return nil, err
	}
	files, err := hidden.From(getenv)()
	if err != nil {
		return nil, err
	}
	b := &buildReads{home: getenv("HOME"), workdir: *e.Workdir, policyDir: dir, hidden: files}
	if runtime.GOOS == "windows" {
		b.home = getenv("USERPROFILE")
	}
	if b.home, err = jobplaces.Resolve(b.home); err != nil {
		return nil, err
	}
	if b.checkout, err = jobplaces.Resolve(checkout); err != nil {
		return nil, err
	}
	for _, place := range jobplaces.Build(getenv, runtime.GOOS, b.checkout, jobplaces.GitCommonDir(b.workdir)) {
		if jobplaces.Within(place, b.checkout) {
			if match, err := hiddenIn(files, place); err != nil || match != "" {
				fmt.Fprintf(stderr, "peer: %s stays closed to this hire, because policy.yaml hides %s\n", place, orUnchecked(match))
				continue
			}
		}
		b.add(place)
	}
	for _, text := range asked {
		place := hireRead(text, b.home)
		found := jobplaces.Openable(place, b.home, "")
		reason := ""
		switch {
		case len(jobplaces.Existing([]string{place})) == 0:
			reason = "it does not exist"
		case len(found) == 0:
			reason = "it holds your whole home folder; name a folder inside it"
		case files.Holds(place) != "":
			reason = "it is inside " + files.Holds(place) + ", which peer hides from every peer"
		default:
			if match, err := hiddenIn(files, place); err != nil || match != "" {
				reason = "policy.yaml hides " + orUnchecked(match)
			}
		}
		if reason != "" {
			fmt.Fprintf(stderr, "peer: hire_reads: %s stays closed: %s\n", text, reason)
			continue
		}
		b.listed = append(b.listed, text)
		for _, place := range found {
			b.add(place)
		}
	}
	slices.Sort(b.open)
	b.open = slices.DeleteFunc(slices.Compact(b.open), func(place string) bool {
		found, err := jobplaces.SignIns(place)
		if err != nil {
			fmt.Fprintf(stderr, "peer: %s stays closed to this hire, because peer could not look for sign-in files there: %v\n", place, err)
			return true
		}
		e.CloseAlso = append(e.CloseAlso, found...)
		return false
	})
	e.CloseAlso = slices.DeleteFunc(e.CloseAlso, func(file string) bool { return slices.Contains(b.open, file) })
	e.ReadAlso = b.open
	e.CommandOutput = func(text string) { b.outputs = append(b.outputs, text) }
	return b, nil
}

func hireRead(text, home string) string {
	if rest, ok := strings.CutPrefix(text, "~/"); ok {
		return filepath.Join(home, filepath.FromSlash(rest))
	}
	return text
}

func lendersIn(getenv func(string) string) (out []string, err error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	dir, err := role.Dir(getenv)
	if err != nil {
		return nil, err
	}
	asked, err := role.LoadHireReads(dir)
	if err != nil || len(asked) == 0 {
		return nil, err
	}
	home := getenv("HOME")
	if runtime.GOOS == "windows" {
		home = getenv("USERPROFILE")
	}
	if home, err = jobplaces.Resolve(home); err != nil {
		return nil, err
	}
	for _, text := range asked {
		out = append(out, jobplaces.Openable(hireRead(text, home), home, "")...)
	}
	return out, nil
}

func (r launchRules) checkBorrowed(seat, repo string, getenv func(string) string) error {
	if r.readLimit("hire") == "" {
		return nil
	}
	lenders, err := lendersIn(getenv)
	if err == nil {
		err = project.CheckHire(repo, lenders)
	}
	var borrows *project.ForeignError
	if err == nil && len(lenders) > 0 && errors.As(project.CheckHire(repo, nil), &borrows) {
		for _, store := range borrows.Stores {
			if place := r.hidden.Holds(store); place != "" {
				return fmt.Errorf("%s: this hire did not start: its Git folder borrows objects from %s, which is inside %s, and peer hides that from every peer. To allow it, list %s under hidden.open in policy.yaml", seat, store, place, place)
			}
		}
	}
	if borrows != nil && r.readLimit("hire") == role.ReadWorktree {
		return fmt.Errorf("%s: this hire did not start: `read: worktree` closes the objects that its Git folder borrows from %s. Leave that limit out, and `hire_reads` opens them", seat, strings.Join(borrows.Stores, " and "))
	}
	if err != nil {
		return fmt.Errorf("%s: this hire did not start, because its Git folder could show it another repository: %w", seat, err)
	}
	return nil
}

// hiddenIn finds what no sandbox can close: a file that only a pattern hides, and a hidden file in the history of a repository in place.
func hiddenIn(files hidden.Files, place string) (string, error) {
	match, err := files.Patterns.In(place)
	if err != nil {
		return "", err
	}
	if match != "" {
		return match + " by a pattern", nil
	}
	real, err := jobplaces.Resolve(place)
	if err != nil {
		return "", err
	}
	if match, err = project.CommittedUnder(real, files.Named(), files.Patterns); match != "" {
		match += ", which Git history there holds"
	}
	return match, err
}

func orUnchecked(match string) string {
	if match == "" {
		return "files that peer could not look for there"
	}
	return match
}

func (b *buildReads) add(place string) {
	if b.hidden.Holds(place) == "" {
		b.open = append(b.open, place)
	}
}

var (
	refusedRead   = regexp.MustCompile(`(?i)no such file|not found|cannot find|can't open|cannot open|cannot access|operation not permitted|permission denied|does not exist|ENOENT|EPERM|EACCES`)
	pathInText    = regexp.MustCompile("(?:~|[A-Za-z]:)?[/\\\\][^\\s'\"`:;,()<>|\\[\\]{}]+")
	missingModule = regexp.MustCompile(`(?i)cannot find (?:module|package) ['"]((?:@[\w.-]+/)?[\w.-]+)`)
)

const maxClosedPaths = 3

func (b *buildReads) closed() (paths, linked []string) {
	for _, text := range b.outputs {
		for line := range strings.Lines(text) {
			if !refusedRead.MatchString(line) {
				continue
			}
			for _, found := range missingModule.FindAllStringSubmatch(line, -1) {
				link := filepath.Join(b.checkout, "node_modules", filepath.FromSlash(found[1]))
				if real, err := jobplaces.Resolve(link); err == nil && !jobplaces.Within(real, link) && b.isClosed(real) && !slices.Contains(linked, found[1]) {
					linked = append(linked, found[1])
				}
			}
			for _, found := range pathInText.FindAllString(b.shortHome(line), -1) {
				if rest, ok := strings.CutPrefix(found, "~"); ok {
					found = b.home + rest
				}
				found = filepath.Clean(strings.TrimRight(found, "."))
				if filepath.IsAbs(found) && b.isClosed(found) && !slices.Contains(paths, found) {
					paths = append(paths, found)
				}
			}
		}
	}
	return paths[:min(len(paths), maxClosedPaths)], linked[:min(len(linked), maxClosedPaths)]
}

func (b *buildReads) shortHome(line string) string {
	for _, home := range []string{b.home, filepath.ToSlash(b.home)} {
		for _, separator := range []string{"/", string(filepath.Separator)} {
			line = strings.ReplaceAll(line, home+separator, "~"+separator)
		}
	}
	return line
}

func (b *buildReads) isClosed(path string) bool {
	real, err := jobplaces.Resolve(path)
	if err != nil || b.hidden.Holds(path) != "" || len(jobplaces.Openable(path, b.home, b.workdir)) == 0 {
		return false
	}
	if !jobplaces.Within(real, b.home) && !jobplaces.Within(real, filepath.Dir(b.checkout)) {
		return false
	}
	if work, err := jobplaces.Resolve(b.workdir); err != nil || jobplaces.Within(real, work) {
		return false
	}
	if git := jobplaces.GitCommonDir(b.workdir); git != "" && jobplaces.Within(real, git) {
		return false
	}
	return !slices.ContainsFunc(b.open, func(open string) bool { return jobplaces.Within(path, open) || jobplaces.Within(real, open) })
}

func (b *buildReads) toOpen(path string) string {
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		if parent := filepath.Dir(path); len(jobplaces.Openable(parent, b.home, b.checkout)) > 0 {
			path = parent
		}
	}
	return b.short(path)
}

func (b *buildReads) short(path string) string {
	if path != b.home && jobplaces.Within(path, b.home) {
		below, _ := filepath.Rel(b.home, path)
		return "~/" + filepath.ToSlash(below)
	}
	return path
}

func (b *buildReads) warn(env *envelope.Envelope, row *registry.Row) {
	if b.workdir == "" || env == nil {
		return
	}
	paths, linked := b.closed()
	add := func(message string) {
		env.Warnings = append(env.Warnings, envelope.Warning{Code: envelope.WarningCodeReadsClosed, Message: message})
	}
	if len(linked) > 0 {
		add("This hire could not load " + strings.Join(linked, ", ") + ": node_modules links to that package's folder in your checkout, which is closed to a hire. " +
			"Install the packages inside the worktree, for example with `npm ci --offline`, so that the links lead to its own copy.")
	}
	if len(paths) == 0 || editsRefused(env) {
		return
	}
	var said, open []string
	for _, path := range paths {
		said = append(said, b.short(path))
		if place := b.toOpen(path); !slices.Contains(open, place) {
			open = append(open, place)
		}
	}
	add(fmt.Sprintf("The hire asked for %s, which is closed: a hire reads only its worktree, the Git history, installed programs, package caches and the project's installed dependencies. These paths come from what its commands printed, so check that the task needs them. "+
		"If it does, `hire_reads: [%s]` in %s opens them, and `peer nudge %s` continues.",
		strings.Join(said, ", "), strings.Join(open, ", "), b.short(filepath.Join(b.policyDir, "policy.yaml")), row.EngagementID))
}
