// completion_cmd.go — `peer completion <shell>`.
//
// Four shells, one source of truth. The verb list and every per-verb flag
// list below are rendered from the SAME tables the help surface and the
// dispatch switch use (helpVerbNames, verbFlags), so a verb added to run()
// and to helpGroups is completable without anyone remembering to edit four
// shell scripts. TestCompletionCoversEveryVerb fails the build if that ever
// stops being true.
//
// PROOF NOTE. "Generated and smoke-tested" could be satisfied by merely
// syntax-checking the file. completion_cmd_test.go instead SOURCES each
// script in a live instance of its shell and confirms a completion
// invocation returns the expected candidates, where the shell exists on
// the machine, and SKIPS WITH A NAMED REASON where it does not — a skip
// is visible in test output; a syntax check masquerading as a live run is
// not.
package main

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
)

const completionUsage = `usage: peer completion <bash|zsh|fish|powershell>

Print a completion script for verbs, flags and agents.

  bash        eval "$(peer completion bash)"
              peer completion bash > /usr/local/etc/bash_completion.d/peer
  zsh         eval "$(peer completion zsh)"
              peer completion zsh > "${fpath[1]}/_peer"
  fish        peer completion fish > ~/.config/fish/completions/peer.fish
  powershell  peer completion powershell | Out-String | Invoke-Expression
              add it to $PROFILE to keep it
`

var verbFlags = map[string][]string{
	"ask":        {"--model", "--effort", "--role", "--define-role", "--brief-file", "--detach", "--timeout", "--at", "--json", "--attach", "--review", "--review-diff-only", "--seats", "--voice", "--voice-file", "--context", "--answer-format", "--synthesize", "--synthesis-brief", "--findings", "--unfenced", "--confirm-unfenced", "--idempotency-key", "-h", "--help"},
	"hire":       {"--actor", "--model", "--effort", "--role", "--define-role", "--voices", "--judge", "--parent", "--dev-build", "--base-ref", "--unfenced", "--confirm-unfenced", "--detach", "--brief-file", "--remove-worktrees", "--json", "--planned", "--diff-voice", "--max-bytes", "--offset", "--preview", "--apply", "--voice", "--keep-worktree", "--dry-run", "--force", "-h", "--help"},
	"promote":    {"--parent"},
	"trust":      {"--remove", "-h", "--help"},
	"nudge":      {"--brief-file", "--json", "-h", "--help"},
	"judge":      {"--criteria", "--timeout", "--detach", "--json", "--unfenced", "--confirm-unfenced", "-h", "--help"},
	"status":     {"--all", "--json", "--verbose", "--since", "--if-version", "--limit", "--cursor", "--reconcile-line", "--now", "--session-hook", "--help"},
	"result":     {"--latest", "--turn", "--raw", "--json", "--ack", "--wait", "--offset", "--max-bytes", "--expected-sha256", "--metadata-only", "--overview", "--findings", "--critique", "--help"},
	"receipt":    {"--json", "--help"},
	"ack":        {"--all", "--undo", "--unack", "--turn", "--json", "--help"},
	"reap":       {"--dry-run", "--force", "--json", "-h", "--help"},
	"watch":      {"--control-only", "--once", "--replay", "--interval", "--max-polls", "--help"},
	"wait":       {"--timeout", "--json"},
	"events":     {"--since", "--limit", "--json", "--help"},
	"ledger":     {"--since", "--dir", "--json"},
	"install":    {"--runtime", "--dry-run"},
	"bridge":     nil,
	"plugin":     {"--host", "--payload", "--out", "--host-version", "--marketplace", "--marketplace-name", "--marketplace-owner", "--help"},
	"mcp-serve":  {"--allow-workdir", "--limits"},
	"doctor":     {"--json", "--help"},
	"team":       {"--json", "--dev-build", "-h", "--help"},
	accessVerb:   {"--role", "--define-role", "--model", "--effort", "--text", "--wider-than", "--limit", "--all", "--json", "-h", "--help"},
	"role":       {"--json", "--name", "--save", "-h", "--help"},
	"seat":       {"--from", "--accept-untested", "--to", "--dry-run", "--json", "-h", "--help"},
	"completion": {"--help"},
	"version":    {"--json", "--components", "--help"},
	"harness":    nil,
	"help":       {"--why", "--json", "--long"},
}

var verbSubcommands = map[string][]string{
	"ask":        {"kill"},
	"ledger":     {"seats", "bead"},
	"install":    {"mcp"},
	"trust":      {"jobs", "beads"},
	"bridge":     {"contract-version"},
	"plugin":     {"emit"},
	accessVerb:   {"explain", "check", "audit", "settings"},
	"role":       {"list", "show", "check", "import"},
	"team":       {"check", "run"},
	"seat":       {"list", "add", "upgrade", "rollback", "remove", "gc"},
	"hire":       {"reap", "finish", "kill", "harvest", "redispatch", "land"},
	"completion": {"bash", "zsh", "fish", "powershell"},
	"help":       helpTopicNames(),
	"harness": {"pretooluse", "subagentstop", "workflow-pretooluse",
		"workflow-posttooluse", "workflow-notification", "workflow-reap"},
}

var completionShells = []string{"bash", "zsh", "fish", "powershell"}

func runCompletion(args []string, stdout, stderr *os.File) int {
	if len(args) != 1 {
		return exitUsage
	}
	switch args[0] {
	case "--help", "-h", "help":
		verbUsage(stdout, "completion")
		return exitOK
	}
	script, err := completionScript(args[0])
	if err != nil {
		reportCLIError(stderr, "completion", "", err)
		if s := suggest(args[0], completionShells); s != "" {
			fmt.Fprintf(stderr, "  did you mean %q?\n", s)
		}
		return exitUsage
	}
	fmt.Fprint(stdout, script)
	return exitOK
}

func completionScript(shell string) (string, error) {
	verbs := helpVerbNames()
	switch shell {
	case "bash":
		return bashCompletion(verbs), nil
	case "zsh":
		return zshCompletion(verbs), nil
	case "fish":
		return fishCompletion(verbs), nil
	case "powershell":
		return powershellCompletion(verbs), nil
	default:
		return "", fmt.Errorf("unknown shell %q (want one of: %s)", shell, strings.Join(completionShells, ", "))
	}
}

func candidatesFor(verb string) []string {
	out := append([]string{}, verbSubcommands[verb]...)
	switch verb {
	case "ask", "judge":
		out = append(out, askseat.AskSeats...)
	case "hire":
		out = append(out, askseat.HireSeats...)
	}
	out = append(out, verbFlags[verb]...)
	sort.Strings(out)
	return out
}

func bashCompletion(verbs []string) string {
	var b strings.Builder
	b.WriteString("# bash completion for peer. Generated by `peer completion bash`.\n")
	b.WriteString("_peer_complete() {\n")
	b.WriteString("  local cur prev verbs\n")
	b.WriteString(`  cur="${COMP_WORDS[COMP_CWORD]}"` + "\n")
	b.WriteString(`  verbs="` + strings.Join(verbs, " ") + `"` + "\n")
	b.WriteString("  if [ \"$COMP_CWORD\" -eq 1 ]; then\n")
	b.WriteString(`    COMPREPLY=( $(compgen -W "$verbs" -- "$cur") )` + "\n")
	b.WriteString("    return 0\n  fi\n")
	b.WriteString(`  case "${COMP_WORDS[1]}" in` + "\n")
	for _, v := range verbs {
		c := candidatesFor(v)
		if len(c) == 0 {
			continue
		}
		fmt.Fprintf(&b, "    %s) COMPREPLY=( $(compgen -W %q -- \"$cur\") ) ;;\n", v, strings.Join(c, " "))
	}
	b.WriteString("    *) COMPREPLY=() ;;\n")
	b.WriteString("  esac\n}\n")
	b.WriteString("complete -F _peer_complete peer\n")
	return b.String()
}

func zshCompletion(verbs []string) string {
	var b strings.Builder
	b.WriteString("#compdef peer\n")
	b.WriteString("# zsh completion for peer. Generated by `peer completion zsh`.\n")
	b.WriteString("_peer() {\n")
	b.WriteString("  local -a verbs\n")
	b.WriteString("  verbs=(" + strings.Join(verbs, " ") + ")\n")
	b.WriteString("  if (( CURRENT == 2 )); then\n")
	b.WriteString("    compadd -a verbs\n    return\n  fi\n")
	b.WriteString("  case ${words[2]} in\n")
	for _, v := range verbs {
		c := candidatesFor(v)
		if len(c) == 0 {
			continue
		}
		fmt.Fprintf(&b, "    %s) compadd %s ;;\n", v, strings.Join(c, " "))
	}
	b.WriteString("  esac\n}\n")
	// Calling it as well makes `eval "$(peer completion zsh)"` work in a live shell; #compdef alone only works from fpath.
	b.WriteString("compdef _peer peer\n")
	return b.String()
}

func fishCompletion(verbs []string) string {
	var b strings.Builder
	b.WriteString("# fish completion for peer. Generated by `peer completion fish`.\n")
	for _, v := range verbs {
		fmt.Fprintf(&b, "complete -c peer -n __fish_use_subcommand -a %s -d %s\n",
			fishQuote(v), fishQuote(helpTopics[v].Summary))
	}
	for _, v := range verbs {
		for _, c := range candidatesFor(v) {
			fmt.Fprintf(&b, "complete -c peer -n '__fish_seen_subcommand_from %s' -a %s\n", v, fishQuote(c))
		}
	}
	return b.String()
}

func fishQuote(s string) string {
	if s == "" {
		s = "peer"
	}
	return "'" + strings.ReplaceAll(s, "'", `\'`) + "'"
}

func powershellCompletion(verbs []string) string {
	var b strings.Builder
	b.WriteString("# PowerShell completion for peer. Generated by `peer completion powershell`.\n")
	b.WriteString("Register-ArgumentCompleter -Native -CommandName peer -ScriptBlock {\n")
	b.WriteString("  param($wordToComplete, $commandAst, $cursorPosition)\n")
	b.WriteString("  $words = $commandAst.CommandElements | ForEach-Object { $_.ToString() }\n")
	b.WriteString("  $verbs = @(" + psList(verbs) + ")\n")
	b.WriteString("  $sub = @{\n")
	for _, v := range verbs {
		c := candidatesFor(v)
		if len(c) == 0 {
			continue
		}
		fmt.Fprintf(&b, "    '%s' = @(%s)\n", v, psList(c))
	}
	b.WriteString("  }\n")
	b.WriteString("  $candidates = if ($words.Count -ge 2 -and $sub.ContainsKey($words[1])) { $sub[$words[1]] } else { $verbs }\n")
	b.WriteString("  $candidates | Where-Object { $_ -like \"$wordToComplete*\" } | ForEach-Object {\n")
	b.WriteString("    [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_)\n")
	b.WriteString("  }\n}\n")
	return b.String()
}

func psList(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	return strings.Join(quoted, ",")
}
