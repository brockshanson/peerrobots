package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/reporoot"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

const accessVerb = "access"

type refusalFacts struct {
	Code      string  `json:"code"`
	Setting   string  `json:"setting,omitempty"`
	Message   string  `json:"message"`
	Fix       string  `json:"fix,omitempty"`
	AskPerson string  `json:"ask_person,omitempty"`
	RunsOn    []jobOn `json:"runs_on,omitempty"`
}

type jobOn struct {
	Job   string `json:"job"`
	Agent string `json:"agent"`
}

func factsOf(err error) refusalFacts {
	var refusal *role.Refusal
	var load *role.LoadError
	var unenforced engage.UnenforcedFenceError
	var missing *driver.SignInError
	switch {
	case errors.As(err, &refusal):
		f := refusalFacts{Code: refusal.Code, Setting: refusal.Subject, Message: refusal.Error()}
		f.Fix, f.AskPerson = refusal.Advice()
		if refusal.Code != role.CodeFolderHidden && refusal.Subject != "hidden" {
			for _, fit := range roleFits(refusal.By, refusal.Policy, refusal.Caller, allowedModels(), []string{"ask", "hire"}) {
				if fit.Runs && agentInstalled(fit.Seat) {
					f.RunsOn = append(f.RunsOn, jobOn{fit.Verb, fit.Seat})
				}
			}
		}
		return f
	case errors.As(err, &load):
		return refusalFacts{Code: roleInvalidCode, Setting: "file", Message: load.Error(), Fix: "Check the file for every mistake at once: peer " + accessVerb + " check <file> --json", AskPerson: "Correct the file that the message names. peer starts nothing until it loads."}
	case errors.As(err, &unenforced):
		return refusalFacts{Code: "fence_unenforced", Setting: "write", Message: unenforced.Error(), Fix: "Use another agent.", AskPerson: "Follow the setup steps in the message, or start this job without a sandbox themselves."}
	case errors.As(err, &missing):
		return refusalFacts{Code: "seat_unavailable", Message: err.Error(), Fix: "Use another agent; peer doctor --json lists the ones that are ready.", AskPerson: "Install the agent, or sign it in."}
	}
	return refusalFacts{Code: "seat_unavailable", Message: cliErrorMessage("this agent can't be used here", err), Fix: "Use another agent; peer doctor --json lists the ones that are ready."}
}

type accessSetting struct {
	Name string `json:"name"`
	// Held is absent at the widest value, where nothing is left to block.
	Value  string            `json:"value"`
	Held   *bool             `json:"held,omitempty"`
	Limit  string            `json:"limit,omitempty"`
	From   []string          `json:"from"`
	Stated map[string]string `json:"stated,omitempty"`
	Means  string            `json:"means"`
}

type accessHidden struct {
	BuiltIn   bool     `json:"built_in"`
	Also      []string `json:"also"`
	Open      []string `json:"open"`
	AlsoCount int      `json:"also_count"`
	OpenCount int      `json:"open_count"`
}

type accessRole struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	SHA256 string `json:"sha256"`
}

type accessReads struct {
	Means  string   `json:"means"`
	Opens  []string `json:"opens"`
	Closes []string `json:"closes"`
}

type accessExplain struct {
	Kind       string          `json:"kind"`
	Job        string          `json:"job"`
	Agent      string          `json:"agent"`
	Role       *accessRole     `json:"role,omitempty"`
	Starts     bool            `json:"starts"`
	Refusal    *refusalFacts   `json:"refusal,omitempty"`
	Project    string          `json:"project,omitempty"`
	Settings   []accessSetting `json:"settings"`
	Reads      accessReads     `json:"reads"`
	Hidden     accessHidden    `json:"hidden"`
	PolicyFile string          `json:"policy_file"`
	Notes      []string        `json:"notes"`
	NotChecked string          `json:"not_checked"`
}

const unknownValue = "unknown"

// insideJob is whether an agent that peer started asks, and its sandbox may keep policy.yaml from it.
func insideJob() bool {
	caller, err := role.CallerFrom(os.Getenv)
	return err != nil || caller.ID != "" || caller.Limits != nil
}

func entries(n int) string {
	if n == 1 {
		return "1 entry"
	}
	return fmt.Sprintf("%d entries", n)
}

const accessNotChecked = "sign-in, quota, whether the vendor is up, Beads for a tracked hire, and the short sandbox test that peer runs just before some jobs; peer doctor checks sign-in"

const accessRule = "policy.yaml is the most that any job may have. It turns nothing on: a job gets what its role states, or the default without one. The one exception is read: a value there replaces the default of asks and hires."

var agentInstalled = func(agent string) bool {
	_, err := exec.LookPath(seatpaths.Command(agent, os.Getenv))
	return err == nil
}

type accessFlags struct {
	json, help, stdin, all bool
	role, text, wider      string
	model, effort          string
	limit                  int
	defined                []string
	words                  []string
}

func parseAccessFlags(args []string) (accessFlags, error) {
	f := accessFlags{limit: 20}
	for i := 0; i < len(args); i++ {
		flag, value, inline := strings.Cut(args[i], "=")
		take := func(into *string) error {
			if !inline {
				if i++; i >= len(args) {
					return fmt.Errorf("%s needs a value", flag)
				}
				value = args[i]
			}
			if value == "" {
				return fmt.Errorf("%s needs a value", flag)
			}
			*into = value
			return nil
		}
		var err error
		switch {
		case args[i] == "-":
			f.stdin = true
		case flag == "-h" || flag == "--help":
			f.help = true
		case args[i] == "--json":
			f.json = true
		case args[i] == "--all":
			f.all = true
		case flag == "--role":
			err = take(&f.role)
		case flag == "--model":
			err = take(&f.model)
		case flag == "--effort":
			err = take(&f.effort)
		case flag == "--define-role":
			var text string
			err = take(&text)
			f.defined = append(f.defined, text)
		case flag == "--text":
			err = take(&f.text)
		case flag == "--wider-than":
			err = take(&f.wider)
		case flag == "--limit":
			var n string
			if err = take(&n); err == nil {
				if f.limit, err = strconv.Atoi(n); err != nil || f.limit < 1 || f.limit > 200 {
					err = fmt.Errorf("--limit takes 1 to 200, got %q", n)
				}
			}
		case strings.HasPrefix(flag, "-"):
			err = fmt.Errorf("unknown flag %s", flag)
		default:
			f.words = append(f.words, args[i])
		}
		if err != nil {
			return f, err
		}
	}
	return f, nil
}

func runAccess(args []string, stdout, stderr *os.File) int {
	usage := func(err error) int {
		message := reportCLIError(stderr, accessVerb, "", err)
		if hasJSONFlag(args) {
			writeAskCLIError(stdout, "usage_error", message, "")
		}
		return exitUsage
	}
	f, err := parseAccessFlags(args)
	if err != nil {
		return usage(err)
	}
	if f.help {
		verbUsage(stdout, accessVerb)
		return exitOK
	}
	if len(f.words) == 0 {
		return usage(errors.New("use explain, check, audit or settings"))
	}
	action, words := f.words[0], f.words[1:]
	if action != "explain" && (f.role != "" || f.defined != nil || f.model != "" || f.effort != "") || action != "check" && (f.text != "" || f.stdin) || action != "audit" && (f.wider != "" || f.all) {
		return usage(fmt.Errorf("that flag doesn't go with %s; see peer %s --help", action, accessVerb))
	}
	switch action {
	case "explain":
		if len(words) != 2 || words[0] != "ask" && words[0] != "hire" {
			return usage(fmt.Errorf("name a job and an agent: peer %s explain ask|hire <agent>", accessVerb))
		}
		return runAccessExplain(f, words[0], seats.Canonical(words[1]), usage, stdout, stderr)
	case "check":
		if n := len(words); n+boolCount(f.stdin, f.text != "") != 1 {
			return usage(errors.New("give one draft: a file, - for standard input, or --text=<the draft>"))
		}
		return runAccessCheck(f, words, usage, stdout, stderr)
	case "audit":
		if len(words) > 1 {
			return usage(errors.New("audit takes at most one engagement id"))
		}
		return runAccessAudit(f, words, usage, stdout, stderr)
	case "settings":
		if len(words) > 0 {
			return usage(errors.New("settings takes no name"))
		}
		return runAccessSettings(f, usage, stdout)
	}
	return usage(fmt.Errorf("unknown command %q; use explain, check, audit or settings", action))
}

func boolCount(values ...bool) int {
	n := 0
	for _, v := range values {
		if v {
			n++
		}
	}
	return n
}

func writeAccessJSON(stdout *os.File, v any) {
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
}

func runAccessExplain(f accessFlags, job, agent string, usage func(error) int, stdout, stderr *os.File) int {
	offered := askseat.AskSeats
	if job == "hire" {
		offered = askseat.HireSeats
	}
	if !slices.Contains(askseat.AskSeats, agent) {
		return usage(fmt.Errorf("unknown agent %q; use one of %s", agent, strings.Join(askseat.AskSeats, ", ")))
	}
	if f.role == "" && len(f.defined) == 1 {
		if only, err := role.Parse([]byte(f.defined[0])); err == nil {
			f.role = only.Name
		}
	}
	r, err := loadOneRole(roleFlags{Name: f.role, Defined: f.defined}, os.Getenv)
	if err != nil {
		return usage(err)
	}
	dir, err := role.Dir(os.Getenv)
	if err != nil {
		return usage(err)
	}
	out := accessExplain{Kind: "access_explain", Job: job, Agent: agent, Settings: []accessSetting{}, Reads: accessReads{Opens: []string{}, Closes: []string{}}, Hidden: accessHidden{BuiltIn: true, Also: []string{}, Open: []string{}},
		PolicyFile: filepath.Join(dir, "policy.yaml"), Notes: []string{}, NotChecked: accessNotChecked}
	if r != nil {
		out.Role = &accessRole{r.Name, r.Source, r.SHA256}
	}
	preview, err := previewAccess(f, job, agent, offered, r)
	if err != nil {
		facts := factsOf(err)
		out.Refusal = &facts
	}
	out.Starts = err == nil
	out.Project, out.Notes = preview.Project, append(out.Notes, preview.Notes...)
	if preview.Reach.Bounds != nil {
		out.Settings = explainSettings(f, agent, preview, r)
		if read := preview.Reach.Bounds["read"]; read.Held && read.Word != "anything" {
			_, out.Reads.Means = fence.ReadWords(read.Word)
		}
		out.Reads.Opens, out.Reads.Closes = append(out.Reads.Opens, preview.Opens...), append(out.Reads.Closes, preview.Closes...)
	}
	if places, _, err := role.LoadHidden(dir); err == nil {
		out.Hidden.AlsoCount, out.Hidden.OpenCount = len(places.Also), len(places.Open)
		if !insideJob() {
			out.Hidden.Also, out.Hidden.Open = append(out.Hidden.Also, places.Also...), append(out.Hidden.Open, places.Open...)
		}
	}
	if f.json {
		writeAccessJSON(stdout, out)
	} else {
		writeAccessExplain(stdout, out)
	}
	if !out.Starts {
		return exitRefused
	}
	return exitOK
}

func previewAccess(f accessFlags, job, agent string, offered []string, r *role.Role) (p accessPreview, err error) {
	var resolve launcherResolver = resolveAskLauncher
	repo := ""
	if job == "hire" {
		resolve = resolveHireLauncher
		if slices.Contains(offered, agent) {
			if repo, err = reporoot.ResolveStrict(); err != nil {
				return p, fmt.Errorf("a hire needs a Git repository: %w", err)
			}
		}
	}
	launcher, model, effort, err := resolveRoleLauncher(resolve, r, agent, f.model, f.effort, os.Getenv, io.Discard)
	if err != nil {
		return p, err
	}
	p.model, p.effort = model, effort
	p.Preview, err = engage.PreviewLaunch(job, launcher, r, os.Getenv, repo, model, effort)
	if err == nil && !agentInstalled(agent) {
		err = driver.SeatMissingError(driver.SeatID(agent), seatpaths.Command(agent, os.Getenv))
	}
	return p, err
}

type accessPreview struct {
	engage.Preview
	model, effort string
}

func choiceSetting(def role.Setting, agent, value, called, fromRole, env string, allowed []string) accessSetting {
	s := accessSetting{Name: def.Name, Value: value, Means: def.Means, Stated: map[string]string{}}
	for _, from := range []struct{ name, word string }{{"call", called}, {"role", fromRole}, {env, os.Getenv(env)}} {
		if from.word == "" {
			continue
		}
		s.Stated[from.name] = from.word
		if s.From == nil {
			s.From = []string{from.name}
		}
	}
	if s.From == nil {
		s.From = []string{"default"}
	}
	if len(allowed) > 0 {
		s.Limit, s.Stated["policy"] = strings.Join(allowed, ", "), strings.Join(allowed, ", ")
	}
	if len(s.Stated) == 0 {
		s.Stated = nil
	}
	return s
}

func explainSettings(f accessFlags, agent string, p accessPreview, r *role.Role) []accessSetting {
	sources := []struct {
		name   string
		limits role.Limits
	}{{"policy", p.Policy}, {"caller", p.Caller}}
	if os.Getenv(role.EnvCallerLimits) == "" {
		sources[1].name = "default"
	}
	if r != nil {
		sources = append(sources, struct {
			name   string
			limits role.Limits
		}{"role", r.Limits})
	}
	var out []accessSetting
	for _, def := range role.Settings() {
		words := role.LimitWords(def.Name)
		if words == nil {
			switch {
			case def.Name == "model":
				out = append(out, choiceSetting(def, agent, p.model, f.model, r.ModelFor(agent), "PEER_MODEL_"+strings.ToUpper(agent), p.Allowed.Model[agent]))
			case def.Name == "effort" && slices.Contains(role.EffortSeats(), agent):
				out = append(out, choiceSetting(def, agent, p.effort, f.effort, r.EffortFor(agent), "PEER_EFFORT_"+strings.ToUpper(agent), p.Allowed.Effort[agent]))
			}
			continue
		}
		s := accessSetting{Name: def.Name, From: []string{}, Means: def.Means}
		bound, known := p.Reach.Bounds[def.Name]
		if s.Value = bound.Word; !known {
			s.Value = unknownValue
		}
		if known && s.Value != words[len(words)-1] {
			held := bound.Held
			s.Held = &held
		}
		for _, from := range sources {
			word := from.limits[def.Name]
			if word == "" {
				continue
			}
			if s.Stated == nil {
				s.Stated = map[string]string{}
			}
			s.Stated[from.name] = word
			switch {
			case s.Limit == word:
				s.From = append(s.From, from.name)
			case s.Limit == "" || role.EffectOf(def.Name, s.Limit, word) == role.EffectNarrower:
				s.Limit, s.From = word, []string{from.name}
			}
		}
		if !known {
			out = append(out, s)
			continue
		}
		if len(s.From) == 0 || role.EffectOf(def.Name, s.Limit, s.Value) == role.EffectNarrower {
			s.From = []string{"default"}
		}
		if s.Limit != "" && role.EffectOf(def.Name, s.Limit, s.Value) == role.EffectWider {
			s.From = []string{"role"}
		}
		out = append(out, s)
	}
	return out
}

func writeAccessExplain(w *os.File, out accessExplain) {
	title := out.Job + " " + out.Agent
	if out.Role != nil {
		title += " as " + out.Role.Name
	}
	if out.Starts {
		fmt.Fprintf(w, "%s: would start\n", title)
	} else {
		fmt.Fprintf(w, "%s: would be refused\n\n", title)
		writeRefusalFacts(w, *out.Refusal)
	}
	if out.Project != "" {
		fmt.Fprintf(w, "\nproject: %s\n", out.Project)
	}
	if len(out.Settings) > 0 {
		values, from := len("allowed"), len("from")
		for _, s := range out.Settings {
			values, from = max(values, len(s.Value)), max(from, len(strings.Join(s.From, ", ")))
		}
		line := func(name, value, by, held string) {
			fmt.Fprintln(w, strings.TrimRight(fmt.Sprintf("%-8s  %-*s  %-*s  %s", name, values, value, from, by, held), " "))
		}
		fmt.Fprintln(w)
		line("", "allowed", "from", "enforced here?")
		for _, s := range out.Settings {
			choice := s.Name == "model" || s.Name == "effort"
			held := "nothing to enforce; this is the widest"
			if s.Value == unknownValue {
				held = "unknown: peer can't tell for this agent here"
			}
			if choice {
				held = ""
				if s.Limit != "" {
					held = "policy allows " + s.Limit
				}
			}
			switch {
			case out.Refusal != nil && out.Refusal.Setting == s.Name:
				held = "refused; see why above"
			case s.Held != nil:
				held = "yes"
				if !*s.Held {
					held = "NO: nothing here stops it"
				}
			}
			line(s.Name, s.Value, strings.Join(s.From, ", "), held)
		}
	}
	hides := "credential files that peer always hides"
	for _, list := range []struct {
		word  string
		n     int
		names []string
	}{{"also", out.Hidden.AlsoCount, out.Hidden.Also}, {"opened", out.Hidden.OpenCount, out.Hidden.Open}} {
		switch {
		case len(list.names) > 0:
			hides += "; " + list.word + " " + strings.Join(list.names, ", ")
		case list.n > 0:
			hides += "; " + list.word + " " + entries(list.n) + " in policy.yaml, not named inside a job"
		}
	}
	fmt.Fprintln(w)
	var rows []labelled
	if out.Reads.Means != "" {
		rows = append(rows, labelled{label: "reads", text: out.Reads.Means})
	}
	for _, place := range out.Reads.Opens {
		rows = append(rows, labelled{label: "opens", text: place, command: true})
	}
	for _, file := range out.Reads.Closes {
		rows = append(rows, labelled{label: "but not", text: file, command: true})
	}
	rows = append(rows, labelled{label: "hidden", text: hides})
	for _, n := range out.Notes {
		rows = append(rows, labelled{label: "note", text: n})
	}
	writeLabelled(w, append(rows, labelled{label: "not checked", text: out.NotChecked})...)
}

func refusalAdviceRows(f refusalFacts) []labelled {
	var rows []labelled
	if f.Fix != "" {
		rows = append(rows, labelled{label: "you can", text: f.Fix})
	}
	if f.AskPerson != "" {
		rows = append(rows, labelled{label: "ask the person to", text: f.AskPerson})
	}
	return rows
}

func writeRefusalFacts(w *os.File, f refusalFacts) {
	rows := append([]labelled{{label: "why", text: f.Message}}, refusalAdviceRows(f)...)
	if len(f.RunsOn) > 0 {
		rows = append(rows, labelled{label: "runs on", text: runsOnText(f.RunsOn)})
	}
	writeLabelled(w, rows...)
}

func runsOnText(on []jobOn) string {
	fits := make([]roleFit, len(on))
	for i, j := range on {
		fits[i] = roleFit{Verb: j.Job, Seat: j.Agent, Runs: true}
	}
	return runsOn(fits)
}

type accessSettingRow struct {
	role.Setting
	Policy string `json:"policy,omitempty"`
}

func runAccessSettings(f accessFlags, usage func(error) int, stdout *os.File) int {
	dir, err := role.Dir(os.Getenv)
	if err != nil {
		return usage(err)
	}
	saved, err := role.SavedPolicy(dir)
	if err != nil {
		return usage(err)
	}
	stated := saved.Stated()
	if insideJob() {
		for name, n := range map[string]int{"hidden.also": len(saved.Hidden.Also), "hidden.open": len(saved.Hidden.Open)} {
			if n > 0 {
				stated[name] = entries(n) + ", not named inside a job"
			}
		}
	}
	out := struct {
		Kind       string             `json:"kind"`
		PolicyFile string             `json:"policy_file"`
		Rule       string             `json:"rule"`
		Settings   []accessSettingRow `json:"settings"`
	}{Kind: "access_settings", PolicyFile: filepath.Join(dir, "policy.yaml"), Rule: accessRule}
	for _, s := range role.Settings() {
		out.Settings = append(out.Settings, accessSettingRow{s, stated[s.Name]})
	}
	if f.json {
		writeAccessJSON(stdout, out)
		return exitOK
	}
	writeLabelled(stdout, labelled{label: "", text: out.Rule}, labelled{label: "", text: "policy file: " + out.PolicyFile})
	for _, s := range out.Settings {
		fmt.Fprintln(stdout, "\n"+s.Name)
		rows := []labelled{{label: "means", text: s.Means}}
		if len(s.Values) > 0 {
			rows = append(rows, labelled{label: "values", text: strings.Join(s.Values, ", ") + " (narrowest first)"})
		}
		now := s.Policy
		if now == "" {
			now = "not stated"
		}
		writeLabelled(stdout, append(rows, labelled{label: "may be in", text: strings.Join(s.In, " and ")}, labelled{label: "your policy", text: now}, labelled{label: "default", text: s.Unstated})...)
	}
	return exitOK
}

type accessJobChange struct {
	Job    string `json:"job"`
	Agent  string `json:"agent"`
	Role   string `json:"role,omitempty"`
	Now    string `json:"now"`
	Draft  string `json:"draft"`
	Reason string `json:"reason,omitempty"`
}

type accessApply struct {
	By      string `json:"by"`
	Why     string `json:"why"`
	Path    string `json:"path"`
	Command string `json:"command,omitempty"`
	After   string `json:"after"`
}

type accessCheck struct {
	Kind        string            `json:"kind"`
	Draft       string            `json:"draft"`
	Name        string            `json:"name,omitempty"`
	Valid       bool              `json:"valid"`
	Problems    []role.Problem    `json:"problems"`
	ComparedTo  string            `json:"compared_to,omitempty"`
	Changes     []role.Change     `json:"changes"`
	Widens      bool              `json:"widens"`
	Agents      []string          `json:"agents_checked"`
	JobsChanged []accessJobChange `json:"jobs_changed"`
	Warnings    []string          `json:"warnings"`
	Apply       *accessApply      `json:"apply,omitempty"`
}

func draftHidden(text string) (hidden.Files, []string, error) {
	config, err := os.MkdirTemp("", "peer-draft-")
	if err != nil {
		return hidden.Files{}, nil, err
	}
	defer os.RemoveAll(config)
	if err := os.Mkdir(filepath.Join(config, "peerrobots"), 0o700); err != nil {
		return hidden.Files{}, nil, err
	}
	if err := os.WriteFile(filepath.Join(config, "peerrobots", "policy.yaml"), []byte(text), 0o600); err != nil {
		return hidden.Files{}, nil, err
	}
	files, unsure, err := hidden.LoadDraft(func(name string) string {
		if name == "XDG_CONFIG_HOME" {
			return config
		}
		return os.Getenv(name)
	}, runtime.GOOS)
	var load *role.LoadError
	if errors.As(err, &load) {
		err = load.Err
	}
	return files, unsure, err
}

func draftFits(r *role.Role, policy, caller role.Limits, allowed role.Allowed, files hidden.Files) []roleFit {
	fits := roleFits(r, policy, caller, allowed, []string{"ask", "hire"})
	if len(files.Also) == 0 {
		return fits
	}
	for i, fit := range fits {
		if !fit.Runs {
			continue
		}
		var resolve launcherResolver = resolveAskLauncher
		if fit.Verb == "hire" {
			resolve = resolveHireLauncher
		}
		launcher, _, _, err := resolve(fit.Seat, "", "", os.Getenv, io.Discard)
		if err != nil {
			continue
		}
		engage.LaunchReach(fit.Verb, launcher, r, policy, caller)
		var refusal *role.Refusal
		if errors.As(engage.HiddenRefusal(fit.Verb, launcher, policy, files), &refusal) {
			fits[i].Runs, fits[i].Code, fits[i].Reason = false, refusal.Code, refusal.Reason
		}
	}
	return fits
}

func readAccessDraft(f accessFlags, words []string) (text, path string, err error) {
	const most = 64 << 10
	switch {
	case f.text != "":
		return f.text, "", nil
	case f.stdin:
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, most))
		return string(raw), "", err
	}
	if path, err = filepath.Abs(words[0]); err != nil {
		return "", "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", "", fmt.Errorf("can't read the draft %q; pass a file, - or --text=<the draft>", words[0])
	}
	if !info.Mode().IsRegular() || info.Size() > most {
		return "", "", fmt.Errorf("%q is not a file of at most %d bytes", words[0], most)
	}
	raw, err := os.ReadFile(path)
	return string(raw), path, err
}

func runAccessCheck(f accessFlags, words []string, usage func(error) int, stdout, stderr *os.File) int {
	text, draftPath, err := readAccessDraft(f, words)
	if err != nil {
		return usage(err)
	}
	dir, err := role.Dir(os.Getenv)
	if err != nil {
		return usage(err)
	}
	draft := role.ReadDraft(dir, text)
	out := accessCheck{Kind: "access_check", Draft: draft.Kind, Problems: append([]role.Problem{}, draft.Problems...), Changes: []role.Change{}, Agents: []string{}, JobsChanged: []accessJobChange{}, Warnings: []string{}}
	for _, agent := range askseat.AskSeats {
		if agentInstalled(agent) {
			out.Agents = append(out.Agents, agent)
		}
	}
	var files hidden.Files
	if draft.Kind == role.InPolicy && len(out.Problems) == 0 {
		var unsure []string
		if files, unsure, err = draftHidden(text); err != nil {
			out.Problems = append(out.Problems, role.Problem{Setting: "hidden", Message: err.Error(), Fix: "Use a full path, or one that starts with ~/. Under open:, name a place that peer hides, exactly as the message gives it."})
		}
		if len(unsure) > 0 {
			out.Warnings = append(out.Warnings, "check never looks for the files a draft names, so it can't say whether these load: "+strings.Join(unsure, ", ")+". A pattern must not reach your whole home folder through a link, and a name with [ ] { } must exist.")
		}
	}
	out.Valid = len(out.Problems) == 0
	if draft.Role != nil {
		out.Name = draft.Role.Name
	}
	if out.Valid {
		if err := compareDraft(&out, draft, files, dir, draftPath); err != nil {
			return usage(err)
		}
	}
	if f.json {
		writeAccessJSON(stdout, out)
	} else {
		writeAccessCheck(stdout, out)
	}
	if !out.Valid {
		return exitRefused
	}
	return exitOK
}

func compareDraft(out *accessCheck, draft role.Draft, files hidden.Files, dir, draftPath string) error {
	caller, err := role.CallerFrom(os.Getenv)
	if err != nil {
		return err
	}
	saved, savedErr := role.SavedPolicy(dir)
	target := filepath.Join(dir, "policy.yaml")
	savedFiles, _ := hidden.From(os.Getenv).Get()
	if draft.Kind == role.InPolicy {
		out.ComparedTo = "the saved policy.yaml"
		if savedErr != nil {
			out.ComparedTo = "no policy, because the saved policy.yaml doesn't load"
		} else if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
			out.ComparedTo = "no policy, because none is saved"
		}
		out.Changes = append(out.Changes, role.PolicyChanges(saved, draft)...)
		if insideJob() {
			out.Changes = countHidden(out.Changes)
		}
		if draft.Policy["read"] == "anything" {
			warning := "read: anything turns off the default that keeps asks to the project and hires to their worktree. A hire or a Codex ask can then open every file your account can read, except hidden ones. Another agent's ask can open your whole project where peer can give it one, with files such as .env and the answers of other asks."
			if len(draft.HireReads) > 0 {
				warning += " It also makes hire_reads pointless."
			}
			out.Warnings = append(out.Warnings, warning)
		}
		names, err := role.Names(dir)
		if err != nil {
			return err
		}
		for _, name := range append([]string{""}, names...) {
			var r *role.Role
			if name != "" {
				if r, err = role.Load(dir, name); err != nil {
					out.Warnings = append(out.Warnings, "The saved role "+name+" doesn't load, so check can't say what this draft changes for it: "+err.Error())
					continue
				}
			}
			before, after := draftFits(r, saved.Policy, caller.Limits, saved.Allowed, savedFiles), draftFits(r, draft.Policy, caller.Limits, draft.Allowed, files)
			out.JobsChanged = append(out.JobsChanged, jobChanges(name, before, after)...)
		}
	} else {
		if savedErr != nil {
			return savedErr
		}
		target = draft.Role.Source
		now, err := role.Load(dir, draft.Role.Name)
		out.ComparedTo = "the saved role " + draft.Role.Name
		if err != nil {
			why := "no role " + draft.Role.Name + " is saved"
			if _, absent := os.Lstat(target); !errors.Is(absent, os.ErrNotExist) {
				why = "the saved role " + draft.Role.Name + " doesn't load: " + err.Error()
			}
			now, out.ComparedTo = nil, "a job without a role, because "+why
		}
		out.Changes = append(out.Changes, role.RoleChanges(now, draft.Role)...)
		after := draftFits(draft.Role, saved.Policy, caller.Limits, saved.Allowed, savedFiles)
		out.Warnings = append(out.Warnings, roleWarnings(draft.Role, after)...)
		before := make([]roleFit, len(after))
		if now != nil {
			before = draftFits(now, saved.Policy, caller.Limits, saved.Allowed, savedFiles)
		}
		out.JobsChanged = append(out.JobsChanged, jobChanges(draft.Role.Name, before, after)...)
	}
	out.Widens = role.Widens(out.Changes)
	out.Apply = applyStep(out, draft, target, draftPath, caller)
	return nil
}

// countHidden keeps the saved policy's hidden entries from a job, unless its draft names them.
func countHidden(changes []role.Change) []role.Change {
	taken := func(c role.Change) bool { return strings.HasPrefix(c.Setting, "hidden.") && c.Now != "not listed" }
	kept := slices.DeleteFunc(slices.Clone(changes), taken)
	for _, setting := range []string{"hidden.also", "hidden.open"} {
		var gone []role.Change
		for _, c := range changes {
			if c.Setting == setting && taken(c) {
				gone = append(gone, c)
			}
		}
		if len(gone) > 0 {
			gone[0].Now = entries(len(gone)) + ", not named inside a job"
			kept = append(kept, gone[0])
		}
	}
	return kept
}

func roleWarnings(r *role.Role, fits []roleFit) []string {
	var out []string
	runs, why := map[string]bool{}, map[string]string{}
	for _, f := range fits {
		if !agentInstalled(f.Seat) {
			continue
		}
		runs[f.Verb] = runs[f.Verb] || f.Runs
		if !f.Runs && why[f.Verb] == "" {
			why[f.Verb] = f.Seat + ": " + f.Reason
		}
	}
	changesProject := r.Limits["write"] == "worktree"
	switch {
	case !runs["ask"] && !runs["hire"]:
		out = append(out, "No agent installed here would run this role. "+strings.TrimSpace(why["ask"]+" "+why["hire"]))
	case changesProject && !runs["hire"]:
		out = append(out, "This role is meant to change the project, but only a hire can, and every hire here would be refused. "+why["hire"])
	case changesProject && runs["ask"]:
		out = append(out, "Only a hire can change the project under this role. An ask gets a scratch folder.")
	}
	if r.Limits["read"] == "worktree" && runs["ask"] {
		out = append(out, "With read: worktree, an ask can't open the project. It sees only what you attach.")
	}
	if r.Limits["read"] == "" || r.Limits["secrets"] == "" {
		out = append(out, "Good as a saved role. A role passed as text for one job, with --define-role, must also state read and secrets.")
	}
	return out
}

func jobChanges(name string, before, after []roleFit) []accessJobChange {
	var out []accessJobChange
	word := func(f roleFit) string {
		switch {
		case f.Seat == "":
			return "no such role"
		case f.Runs:
			return "runs"
		}
		return "refused"
	}
	for i, a := range after {
		if now, then := word(before[i]), word(a); now != then && agentInstalled(a.Seat) {
			out = append(out, accessJobChange{Job: a.Verb, Agent: a.Seat, Role: name, Now: now, Draft: then, Reason: a.Reason})
		}
	}
	return out
}

func applyStep(out *accessCheck, draft role.Draft, target, draftPath string, caller role.Caller) *accessApply {
	a := &accessApply{By: "anyone", Why: "It lets no agent do more than now.", Path: target}
	switch {
	case out.Widens:
		a.By, a.Why = "person", "It lets agents do more. Show the person who runs peer the changes and this step; don't do it for them."
	case caller.ID != "" || caller.Limits != nil:
		a.By, a.Why = "person", "This was asked from inside a job that peer started, and a job may not change roles or the policy."
	case draft.Kind == role.InPolicy:
		a.By, a.Why = "person", "It lets no agent do more, but the policy applies to every job, so the person who runs peer decides."
	}
	if draftPath != "" && draftPath != target {
		if runtime.GOOS == "windows" {
			a.Command = fmt.Sprintf("New-Item -ItemType Directory -Force %s | Out-Null; Copy-Item -LiteralPath %s -Destination %s", shelltext.PowerShell(filepath.Dir(target)), shelltext.PowerShell(draftPath), shelltext.PowerShell(target))
		} else {
			a.Command = fmt.Sprintf("mkdir -p %s && cp %s %s", shelltext.POSIX(filepath.Dir(target)), shelltext.POSIX(draftPath), shelltext.POSIX(target))
		}
	}
	a.After = "peer " + accessVerb + " explain ask|hire <agent>"
	if draft.Role != nil && draft.Role.Limits["write"] == "worktree" {
		a.After = "peer " + accessVerb + " explain hire <agent>"
	}
	if draft.Kind == role.InRole {
		a.After = strings.Replace(a.After, "ask|hire", "ask", 1) + " --role " + out.Name
	}
	return a
}

func writeAccessCheck(w *os.File, out accessCheck) {
	what := "policy"
	if out.Draft == role.InRole {
		what = "role " + out.Name
	}
	if !out.Valid {
		fmt.Fprintf(w, "This %s draft would not load. %d to correct:\n", out.Draft, len(out.Problems))
		for _, p := range out.Problems {
			where := p.Setting
			if p.Line > 0 {
				where += fmt.Sprintf(" (line %d)", p.Line)
			}
			fmt.Fprintf(w, "\n%s\n", fileName(where))
			writeLabelled(w, labelled{label: "wrong", text: p.Message}, labelled{label: "fix", text: p.Fix})
		}
		return
	}
	fmt.Fprintf(w, "This %s draft loads. Nothing was saved.\n\nCompared to %s:\n", what, out.ComparedTo)
	if len(out.Changes) == 0 {
		fmt.Fprintln(w, "  no difference")
	}
	for _, c := range out.Changes {
		fmt.Fprintf(w, "  %-9s %-12s %s, was %s\n", c.Effect, fileName(c.Setting), fileName(c.Draft), fileName(c.Now))
	}
	fmt.Fprintf(w, "\nJobs that would start or stop running, on the agents installed here (%s):\n", strings.Join(out.Agents, ", "))
	if len(out.JobsChanged) == 0 {
		fmt.Fprintln(w, "  none")
	} else {
		for _, j := range out.JobsChanged {
			name := j.Job + " " + j.Agent
			if j.Role != "" {
				name += " as " + j.Role
			}
			line := fmt.Sprintf("%s: %s, was %s", name, j.Draft, j.Now)
			if j.Reason != "" {
				line += ". " + j.Reason
			}
			for i, part := range wrapWords(seatText(w, line), pageWidth()-4) {
				fmt.Fprintln(w, []string{"  ", "    "}[min(i, 1)]+part)
			}
		}
	}
	fmt.Fprintln(w)
	for _, warning := range out.Warnings {
		writeLabelled(w, labelled{label: "watch out", text: warning})
	}
	rows := []labelled{{label: "who may save it", text: map[string]string{"person": "only the person who runs peer. ", "anyone": "anyone, an agent included. "}[out.Apply.By] + out.Apply.Why}, {label: "save it as", text: out.Apply.Path, command: true}}
	if out.Apply.Command != "" {
		rows = append(rows, labelled{label: "command", text: out.Apply.Command, command: true})
	}
	writeLabelled(w, append(rows, labelled{label: "then check", text: out.Apply.After, command: true})...)
}
