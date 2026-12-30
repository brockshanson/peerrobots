package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

const roleInvalidCode = "role_config_invalid"

func extractRoleFlag(args []string) (name string, rest []string, err error) {
	rest = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		flag, value, inline := strings.Cut(arg, "=")
		if flag != "--role" {
			rest = append(rest, arg)
			continue
		}
		if name != "" {
			return "", nil, errors.New("--role may be given only once")
		}
		if !inline {
			if i++; i < len(args) {
				value = args[i]
			}
		}
		if value == "" || strings.HasPrefix(value, "-") {
			return "", nil, errors.New("--role requires a name; see peer role list")
		}
		name = value
	}
	return name, rest, nil
}

func loadNamedRole(name string, getenv func(string) string) (*role.Role, error) {
	if name == "" {
		return nil, nil
	}
	dir, err := role.Dir(getenv)
	if err != nil {
		return nil, err
	}
	return role.Load(dir, name)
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
	var refusal *role.Refusal
	message := ""
	var next []labelled
	if errors.As(err, &refusal) {
		message = refusal.Error()
		if refusal.By != nil {
			if on := runsOn(roleFits(refusal.By, refusal.Policy, []string{"ask", "hire"})); on != "" {
				next = append(next, labelled{label: "runs on", text: on})
			}
		}
	} else {
		var load *role.LoadError
		errors.As(err, &load)
		message = load.Error()
	}
	writeCodedError(stderr, verb, code, message, next...)
	if jsonOut {
		for _, n := range next {
			message += "; " + n.label + ": " + n.text
		}
		writeAskCLIError(stdout, code, message, id)
	}
	return exit, true
}

type roleFit struct {
	Verb   string `json:"verb"`
	Seat   string `json:"seat"`
	Runs   bool   `json:"runs"`
	Code   string `json:"code,omitempty"`
	Reason string `json:"reason,omitempty"`
}

func roleFits(r *role.Role, policy role.Limits, verbs []string) []roleFit {
	var fits []roleFit
	for _, verb := range verbs {
		offered, resolve := askseat.AskSeats, resolveAskLauncher
		if verb == "hire" {
			offered, resolve = askseat.HireSeats, resolveHireLauncher
		}
		for _, seat := range offered {
			fit := roleFit{Verb: verb, Seat: seat}
			launcher, _, _, err := resolve(seat, "", "", os.Getenv, io.Discard)
			if err != nil {
				fit.Code, fit.Reason = "seat_unavailable", err.Error()
			} else if refusal := role.Check(r, policy, engage.LaunchReach(verb, launcher, r, policy)); refusal != nil {
				fit.Code, fit.Reason = refusal.Code, refusal.Reason
			} else {
				fit.Runs = true
			}
			fits = append(fits, fit)
		}
	}
	return fits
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
	Policy      role.Limits    `json:"policy"`
	Fits        []roleFit      `json:"fits"`
}

func runRole(args []string, stdout, stderr *os.File) int {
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
		return usage(errors.New("use list, show or check"))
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
		return usage(fmt.Errorf("unknown command %q; use list, show or check", verb))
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
	fits := roleFits(r, policy, []string{"ask", "hire"})
	if jsonOut {
		json.NewEncoder(stdout).Encode(roleCheckOutput{Kind: "role_check", Name: r.Name, SHA256: r.SHA256, Source: r.Source, Description: r.Description, Needs: r.Needs, Limits: r.Limits, LeftOut: r.LeftOut(policy), Policy: policy, Fits: fits})
	} else {
		writeRoleCheck(stdout, r, policy, fits)
	}
	if runsOn(fits) == "" {
		return exitRefused
	}
	return exitOK
}

func writeRoleCheck(w io.Writer, r *role.Role, policy role.Limits, fits []roleFit) {
	needs := "nothing"
	if len(r.Needs) > 0 {
		needs = strings.Join(r.Needs, ", ")
	}
	cap := "none"
	if policy != nil {
		cap = policy.Summary()
	}
	fmt.Fprintf(w, "%s  %s  %s\n%s\n\n", r.Name, r.SHA256[:12], r.Source, r.Description)
	rows := []labelled{{label: "limits", text: r.Limits.Summary()}}
	if left := leftOutText(r.LeftOut(policy)); left != "" {
		rows = append(rows, labelled{label: "left out", text: left})
	}
	writeLabelled(w, append(rows, labelled{label: "needs", text: needs}, labelled{label: "policy", text: cap})...)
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
