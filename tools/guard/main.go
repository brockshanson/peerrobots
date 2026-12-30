// Command guard refuses code shapes that have broken PeerRobots before.
//
// Each rule stands for a class of past bugs, not for one of them. Findings that
// were here when a rule was added are counted per function in baseline.json;
// the counts only go down. The test in this package runs every rule on the
// repository, so go test ./... enforces them.
//
//	go run ./tools/guard             # exit 1 on a finding the baseline lacks
//	go run ./tools/guard -list       # print every finding, old ones too
//	go run ./tools/guard -explain    # say what each rule is for
//	go run ./tools/guard -write      # lower baseline.json to the current counts
//	go run ./tools/guard -C <dir>    # check another checkout, without its baseline
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Finding is one place that breaks a rule. Scope is the enclosing function, or
// the file for rules that are not about Go, so moving code keeps its key.
type Finding struct {
	Rule, File, Scope, Detail string
	Line                      int
}

func (f Finding) key() string { return f.Rule + " " + f.File + " " + f.Scope }

func (f Finding) String() string {
	return fmt.Sprintf("%s:%d: [%s] %s", f.File, f.Line, f.Rule, f.Detail)
}

// Report holds the findings and how much each rule looked at. A rule that
// looked at nothing is broken, not satisfied.
type Report struct {
	Findings []Finding
	Seen     map[string]int
}

func (r *Report) saw(rule string) { r.Seen[rule]++ }

func (r *Report) add(rule, file string, line int, scope, format string, args ...any) {
	r.Findings = append(r.Findings, Finding{Rule: rule, File: file, Line: line, Scope: scope, Detail: fmt.Sprintf(format, args...)})
}

// Scan runs every rule on the checkout at root.
func Scan(root string) (*Report, error) {
	report := &Report{Seen: map[string]int{}}
	files, err := listFiles(root)
	if err != nil {
		return nil, err
	}
	if err := scanGo(root, files, report); err != nil {
		return nil, err
	}
	if err := scanTree(root, files, report); err != nil {
		return nil, err
	}
	sort.SliceStable(report.Findings, func(i, j int) bool {
		a, b := report.Findings[i], report.Findings[j]
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
	return report, nil
}

func counts(findings []Finding) map[string]int {
	out := map[string]int{}
	for _, f := range findings {
		out[f.key()]++
	}
	return out
}

// Fresh returns the findings in scopes that hold more than the baseline allows.
func Fresh(findings []Finding, baseline map[string]int) []Finding {
	have := counts(findings)
	var out []Finding
	for _, f := range findings {
		if have[f.key()] > baseline[f.key()] {
			out = append(out, f)
		}
	}
	return out
}

func lowered(findings []Finding, baseline map[string]int) map[string]int {
	out := map[string]int{}
	for key, n := range counts(findings) {
		if allowed := baseline[key]; allowed > 0 {
			out[key] = min(n, allowed)
		}
	}
	return out
}

const baselinePath = "tools/guard/baseline.json"

func readBaseline(root string) (map[string]int, error) {
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(baselinePath)))
	if err != nil {
		return nil, err
	}
	baseline := map[string]int{}
	return baseline, json.Unmarshal(raw, &baseline)
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("guard", flag.ContinueOnError)
	flags.SetOutput(stderr)
	other := flags.String("C", "", "check the checkout in this folder, without a baseline")
	list := flags.Bool("list", false, "print every finding")
	explain := flags.Bool("explain", false, "say what each rule is for")
	write := flags.Bool("write", false, "lower the baseline to the current counts")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *explain {
		for _, r := range rules {
			fmt.Fprintf(stdout, "%-14s %s\n%14s instead: %s\n", r.Name, r.Why, "", r.Instead)
		}
		return 0
	}
	root := "."
	if *other != "" {
		root = *other
	}
	report, err := Scan(root)
	if err != nil {
		fmt.Fprintln(stderr, "guard:", err)
		return 2
	}
	baseline := map[string]int{}
	if *other == "" {
		if baseline, err = readBaseline(root); err != nil {
			fmt.Fprintln(stderr, "guard:", err)
			return 2
		}
	}
	if *write {
		raw, _ := json.MarshalIndent(lowered(report.Findings, baseline), "", "  ")
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(baselinePath)), append(raw, '\n'), 0o644); err != nil {
			fmt.Fprintln(stderr, "guard:", err)
			return 2
		}
		return 0
	}
	shown := Fresh(report.Findings, baseline)
	if *list {
		shown = report.Findings
	}
	named := map[string]bool{}
	for _, f := range shown {
		fmt.Fprintln(stdout, f)
		named[f.Rule] = true
	}
	for _, r := range rules {
		if named[r.Name] {
			fmt.Fprintf(stdout, "\n%s: %s\n  instead: %s\n", r.Name, r.Why, r.Instead)
		}
	}
	if *list || len(shown) == 0 {
		return 0
	}
	return 1
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func hasAnyPrefix(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
