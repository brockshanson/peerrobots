package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

const roleInvalidCode = "role_config_invalid"

type roleFlags struct {
	Name    string
	Defined []string
}

func extractRoleFlags(args []string) (flags roleFlags, rest []string, err error) {
	rest = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		flag, value, inline := strings.Cut(arg, "=")
		if flag != "--role" && flag != "--define-role" {
			rest = append(rest, arg)
			continue
		}
		if !inline {
			if i++; i < len(args) {
				value = args[i]
			}
		}
		if flag == "--define-role" {
			if value == "" {
				return roleFlags{}, nil, errors.New("--define-role requires the text of a role file")
			}
			flags.Defined = append(flags.Defined, value)
			continue
		}
		if flags.Name != "" {
			return roleFlags{}, nil, errors.New("--role may be given only once")
		}
		if value == "" || strings.HasPrefix(value, "-") {
			return roleFlags{}, nil, errors.New("--role requires a name; see peer role list")
		}
		flags.Name = value
	}
	return flags, rest, nil
}

type roleBook struct {
	dir     string
	defined map[string]*role.Role
	used    map[string]bool
}

func openRoleBook(defined []string, getenv func(string) string) (*roleBook, error) {
	dir, err := role.Dir(getenv)
	if err != nil {
		return nil, err
	}
	book := &roleBook{dir: dir, defined: map[string]*role.Role{}, used: map[string]bool{}}
	for _, text := range defined {
		r, err := role.ParseDefined(dir, text)
		if err != nil {
			return nil, err
		}
		if book.defined[r.Name] != nil {
			return nil, fmt.Errorf("role %q is defined twice", r.Name)
		}
		book.defined[r.Name] = r
	}
	return book, nil
}

func (b *roleBook) load(name string) (*role.Role, error) {
	if r := b.defined[name]; r != nil {
		b.used[name] = true
		return r, nil
	}
	return role.Load(b.dir, name)
}

func (b *roleBook) checkAllUsed() error {
	for name := range b.defined {
		if !b.used[name] {
			return fmt.Errorf("role %q is defined but nothing runs it; name it with --role or --voice <agent>:@%s", name, name)
		}
	}
	return nil
}

func loadOneRole(flags roleFlags, getenv func(string) string) (*role.Role, error) {
	if flags.Name == "" && len(flags.Defined) == 0 {
		return nil, nil
	}
	book, err := openRoleBook(flags.Defined, getenv)
	if err != nil {
		return nil, err
	}
	var r *role.Role
	if flags.Name != "" {
		if r, err = book.load(flags.Name); err != nil {
			return nil, err
		}
	}
	return r, book.checkAllUsed()
}

func checkComposedRole(r *role.Role, request string) error {
	if r == nil {
		return nil
	}
	if n := len(r.Compose(request)); n > maxComposedRequestBytes {
		return fmt.Errorf("the request would be %d bytes with role %s; the limit is %d", n, r.Name, maxComposedRequestBytes)
	}
	return nil
}

func roleErrorFacts(err error) (exit int, code string, ok bool) {
	var refusal *role.Refusal
	if errors.As(err, &refusal) {
		return exitRefused, refusal.Code, true
	}
	var load *role.LoadError
	if errors.As(err, &load) {
		return exitUsage, roleInvalidCode, true
	}
	return 0, "", false
}

func reportRoleError(stdout, stderr *os.File, verb string, jsonOut bool, id string, err error) (int, bool) {
	exit, code, ok := roleErrorFacts(err)
	if !ok {
		return 0, false
	}
	facts := factsOf(err)
	message := facts.Message
	var next []labelled
	if on := runsOnText(facts.RunsOn); on != "" {
		next = append(next, labelled{label: "runs on", text: on})
	}
	next = append(next, refusalAdviceRows(facts)...)
	writeCodedError(stderr, verb, code, message, next...)
	if jsonOut {
		for _, n := range next {
			message += "; " + n.label + ": " + strings.TrimSuffix(n.text, ".")
		}
		facts.Code = code
		writeRefusedStart(stdout, message, id, facts)
	}
	return exit, true
}

type launcherResolver func(seat, model, effort string, getenv func(string) string, stderr io.Writer) (driver.Launcher, string, string, error)

// resolveRoleLauncher passes on the role's model as if the call had named it (ADR 0007).
func resolveRoleLauncher(resolve launcherResolver, r *role.Role, seat, model, effort string, getenv func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
	canonical := seats.Canonical(seat)
	var from role.Choice
	if named := r.ModelFor(canonical); model == "" && named != "" {
		model, from = named, role.Choice{canonical: named}
	}
	if named := r.EffortFor(canonical); effort == "" && named != "" {
		effort = named
		from = role.Choice{canonical: strings.TrimSpace(from[canonical] + " " + named + " effort")}
	}
	launcher, model, effort, err := resolve(seat, model, effort, getenv, stderr)
	if from != nil && err == nil {
		fmt.Fprintf(stderr, "peer: role %s chose %s\n", r.Name, from)
	}
	return launcher, model, effort, err
}

func allowedModels() role.Allowed {
	dir, err := role.Dir(os.Getenv)
	if err != nil {
		return role.Allowed{}
	}
	allowed, _ := role.LoadAllowed(dir)
	return allowed
}

type roleFit struct {
	Verb   string `json:"verb"`
	Seat   string `json:"seat"`
	Runs   bool   `json:"runs"`
	Code   string `json:"code,omitempty"`
	Reason string `json:"reason,omitempty"`
}

func roleFits(r *role.Role, policy, caller role.Limits, allowed role.Allowed, verbs []string) []roleFit {
	var fits []roleFit
	for _, verb := range verbs {
		offered := askseat.AskSeats
		if verb == "hire" {
			offered = askseat.HireSeats
		}
		for _, seat := range offered {
			fits = append(fits, fitRole(r, policy, caller, allowed, verb, seat))
		}
	}
	return fits
}

func fitRole(r *role.Role, policy, caller role.Limits, allowed role.Allowed, verb, seat string) roleFit {
	var resolve launcherResolver = resolveAskLauncher
	if verb == "hire" {
		resolve = resolveHireLauncher
	}
	fit := roleFit{Verb: verb, Seat: seat}
	launcher, model, effort, err := resolveRoleLauncher(resolve, r, seat, "", "", os.Getenv, io.Discard)
	if err != nil {
		fit.Code, fit.Reason = "seat_unavailable", err.Error()
	} else if refusal := allowed.Check(r, verb, seat, model, effort); refusal != nil {
		fit.Code, fit.Reason = refusal.Code, refusal.Reason
	} else if refusal := role.CheckFor(r, policy, caller, engage.LaunchReach(verb, launcher, r, policy, caller)); refusal != nil {
		fit.Code, fit.Reason = refusal.Code, refusal.Reason
	} else {
		fit.Runs = true
	}
	return fit
}

func runsOn(fits []roleFit) string {
	var parts []string
	for _, verb := range []string{"ask", "hire"} {
		var seats []string
		for _, f := range fits {
			if f.Verb == verb && f.Runs {
				seats = append(seats, f.Seat)
			}
		}
		if len(seats) > 0 {
			parts = append(parts, verb+" "+strings.Join(seats, ", "))
		}
	}
	return strings.Join(parts, "; ")
}

type roleCheckOutput struct {
	Kind        string         `json:"kind"`
	Name        string         `json:"name"`
	SHA256      string         `json:"sha256"`
	Source      string         `json:"source"`
	Description string         `json:"description"`
	Needs       []string       `json:"needs"`
	Limits      role.Limits    `json:"limits"`
	LeftOut     []role.Applied `json:"left_out"`
	Model       role.Choice    `json:"model,omitempty"`
	Effort      role.Choice    `json:"effort,omitempty"`
	Policy      role.Limits    `json:"policy"`
	Caller      role.Limits    `json:"caller,omitempty"`
	Fits        []roleFit      `json:"fits"`
}

func runRole(args []string, stdout, stderr *os.File) int {
	if len(args) > 0 && args[0] == "import" {
		return runRoleImport(args[1:], stdout, stderr)
	}
	jsonOut := hasJSONFlag(args)
	usage := func(err error) int {
		message := reportCLIError(stderr, "role", "", err)
		if jsonOut {
			writeAskCLIError(stdout, "usage_error", message, "")
		}
		return exitUsage
	}
	var words []string
	for _, arg := range args {
		switch {
		case arg == "-h" || arg == "--help":
			verbUsage(stdout, "role")
			return exitOK
		case arg == "--json":
		case strings.HasPrefix(arg, "-"):
			return usage(fmt.Errorf("unknown flag %s", arg))
		default:
			words = append(words, arg)
		}
	}
	if len(words) == 0 {
		return usage(errors.New("use list, show, check or import"))
	}
	verb, words := words[0], words[1:]
	dir, err := role.Dir(os.Getenv)
	if err != nil {
		return usage(err)
	}
	if warning := role.StrayPolicy(dir); warning != "" {
		fmt.Fprintf(stderr, "peer: %s\n", warning)
	}
	switch verb {
	case "list":
		if len(words) > 0 {
			return usage(errors.New("peer role list takes no name"))
		}
		return runRoleList(dir, jsonOut, stdout, stderr)
	case "show", "check":
		if len(words) != 1 {
			return usage(fmt.Errorf("peer role %s takes one name; see peer role list", verb))
		}
	default:
		return usage(fmt.Errorf("unknown command %q; use list, show, check or import", verb))
	}
	r, err := role.Load(dir, words[0])
	if err != nil {
		return usage(err)
	}
	if verb == "show" {
		if jsonOut {
			return usage(errors.New("peer role show does not take --json"))
		}
		fmt.Fprint(stdout, r.Text)
		if policy, err := role.LoadPolicy(dir); err != nil {
			reportCLIError(stderr, "role show", "", err)
		} else if left := leftOutText(r.LeftOut(policy)); left != "" {
			fmt.Fprintf(stderr, "peer: left out of this role: %s\n", left)
		}
		return exitOK
	}
	policy, err := role.LoadPolicy(dir)
	if err != nil {
		code, _ := reportRoleError(stdout, stderr, "role check", jsonOut, "", err)
		return code
	}
	caller, err := role.CallerFrom(os.Getenv)
	if err != nil {
		code, _ := reportRoleError(stdout, stderr, "role check", jsonOut, "", err)
		return code
	}
	allowed, err := role.LoadAllowed(dir)
	if err != nil {
		code, _ := reportRoleError(stdout, stderr, "role check", jsonOut, "", err)
		return code
	}
	fits := roleFits(r, policy, caller.Limits, allowed, []string{"ask", "hire"})
	if jsonOut {
		json.NewEncoder(stdout).Encode(roleCheckOutput{Kind: "role_check", Name: r.Name, SHA256: r.SHA256, Source: r.Source, Description: r.Description, Needs: r.Needs, Limits: r.Limits, LeftOut: r.LeftOut(policy), Model: r.Model, Effort: r.Effort, Policy: policy, Caller: caller.Limits, Fits: fits})
	} else {
		writeRoleCheck(stdout, r, policy, caller.Limits, allowed, fits)
	}
	if runsOn(fits) == "" {
		return exitRefused
	}
	return exitOK
}

func writeRoleCheck(w io.Writer, r *role.Role, policy, caller role.Limits, allowed role.Allowed, fits []roleFit) {
	needs := "nothing"
	if len(r.Needs) > 0 {
		needs = strings.Join(r.Needs, ", ")
	}
	cap := "none"
	if policy != nil {
		cap = policy.Summary()
	}
	if text := allowed.String(); text != "" {
		cap = strings.TrimPrefix(cap+"; "+text, "none; ")
	}
	fmt.Fprintf(w, "%s  %s  %s\n%s\n\n", r.Name, r.SHA256[:12], r.Source, r.Description)
	rows := []labelled{{label: "limits", text: r.Limits.Summary()}}
	if left := leftOutText(r.LeftOut(policy)); left != "" {
		rows = append(rows, labelled{label: "left out", text: left})
	}
	rows = append(rows, labelled{label: "needs", text: needs})
	for _, choice := range []labelled{{label: "model", text: r.Model.String()}, {label: "effort", text: r.Effort.String()}} {
		if choice.text != "" {
			rows = append(rows, choice)
		}
	}
	rows = append(rows, labelled{label: "policy", text: cap})
	if caller != nil {
		rows = append(rows, labelled{label: "caller", text: caller.Summary()})
	}
	writeLabelled(w, rows...)
	if leaves := r.Leaves(); leaves != "" {
		fmt.Fprintf(w, "\n%s\n", leaves)
	}
	fmt.Fprintln(w)
	for _, f := range fits {
		outcome := "runs"
		if !f.Runs {
			outcome = "refused: " + f.Reason
		}
		fmt.Fprintf(w, "%-5s %-8s %s\n", f.Verb, f.Seat, outcome)
	}
}

func leftOutText(left []role.Applied) string {
	parts := make([]string, len(left))
	for i, a := range left {
		parts[i] = fmt.Sprintf("%s is %s (%s)", a.Limit, a.Value, a.From)
	}
	return strings.Join(parts, "; ")
}

type roleListEntry struct {
	Name        string `json:"name"`
	Source      string `json:"source,omitempty"`
	Description string `json:"description,omitempty"`
	Error       string `json:"error,omitempty"`
}

func runRoleList(dir string, jsonOut bool, stdout, stderr *os.File) int {
	names, err := role.Names(dir)
	if err != nil {
		message := reportCLIError(stderr, "role list", "could not read the roles folder", err)
		if jsonOut {
			writeAskCLIError(stdout, "transaction_failed", message, "")
		}
		return exitTransactionError
	}
	entries := make([]roleListEntry, len(names))
	for i, name := range names {
		entries[i].Name = name
		r, err := role.Load(dir, name)
		if err != nil {
			entries[i].Error = err.Error()
			continue
		}
		entries[i].Source, entries[i].Description = r.Source, r.Description
	}
	if jsonOut {
		json.NewEncoder(stdout).Encode(struct {
			Kind  string          `json:"kind"`
			Roles []roleListEntry `json:"roles"`
		}{"role_list", entries})
		return exitOK
	}
	for _, e := range entries {
		if e.Error != "" {
			fmt.Fprintf(stdout, "%-16s does not load: %s\n", e.Name, seatText(stdout, e.Error))
			continue
		}
		fmt.Fprintf(stdout, "%-16s %s\n", e.Name, e.Description)
	}
	return exitOK
}

func runRoleImport(args []string, stdout, stderr *os.File) int {
	fail := func(err error) int {
		reportCLIError(stderr, "role import", "", err)
		return exitUsage
	}
	var files []string
	var name string
	save := false
	for i := 0; i < len(args); i++ {
		flag, value, inline := strings.Cut(args[i], "=")
		switch {
		case flag == "-h" || flag == "--help":
			verbUsage(stdout, "role")
			return exitOK
		case flag == "--save" && !inline:
			save = true
		case flag == "--name":
			if !inline {
				if i++; i < len(args) {
					value = args[i]
				}
			}
			if !role.ValidName(value) {
				return fail(errors.New("--name needs a role name: lowercase letters, digits and dashes, starting with a letter"))
			}
			name = value
		case strings.HasPrefix(flag, "-"):
			return fail(fmt.Errorf("unknown flag %s", flag))
		default:
			files = append(files, args[i])
		}
	}
	if len(files) != 1 {
		return fail(errors.New("peer role import takes one agent file"))
	}
	caller, err := role.CallerFrom(os.Getenv)
	if err != nil {
		return fail(err)
	}
	if save && (caller.ID != "" || caller.Limits != nil) {
		return fail(errors.New("a peer cannot save a role; print it and let the person who runs peer save it"))
	}
	d, notes, err := role.ReadAgent(files[0], name)
	if err != nil {
		return fail(err)
	}
	dir, err := role.Dir(os.Getenv)
	if err != nil {
		return fail(err)
	}
	r, err := role.ParseDefined(dir, d.Text())
	if err != nil {
		return fail(fmt.Errorf("%w; choose another with --name", err))
	}
	fmt.Fprint(stdout, r.Text)
	for _, n := range notes {
		fmt.Fprintf(stderr, "note: %s\n", n)
	}
	if !save {
		fmt.Fprintln(stderr, "Nothing was saved. Check the limits, then run it again with --save.")
		return exitOK
	}
	path, err := role.Save(dir, r)
	if err != nil {
		return fail(err)
	}
	fmt.Fprintf(stderr, "Saved to %s\nSee where it runs: peer role check %s\n", path, r.Name)
	return exitOK
}
