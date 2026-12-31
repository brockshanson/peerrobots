package main

import (
	"fmt"
	"os"
	"strings"
)

var setupVerbNames = []string{"guide", "journey", "detect", "plan", "apply", "verify", "uninstall", "ubuntu", "windows", "apparmor", "version", "help"}

var setupHelpPages = map[string]string{
	"guide": guideUsage,
	"detect": `usage: peer-setup detect [--probe] [--json]

Report this machine's platform, peer runtime, Go toolchain, and host
surfaces with their installed peer bridges. Changes nothing.

Without --probe no host CLI is run, and its version and plugin registration
show as "not probed". --probe runs each host's own --version and plugin-list
commands, which may write their own files and reach the network.

  --probe             also run installed host CLIs for their version
                      and plugin registration
  --json              machine-readable detection
`,
	"plan": `usage: peer-setup plan [--preset <name>] [--out <path>] [--include-host-wide] [--json]

Compute an install plan. Changes nothing except the requested artifact.
The artifact carries a digest; apply refuses a plan edited after writing.
Always runs the installed host CLIs, as detect --probe does.

  --preset <name>     standalone | claude | codex | all-hosts
                      (default: whatever detect recommends here)
  --out <path>        write the frozen plan artifact
  --include-host-wide when CLAUDE_CONFIG_DIR or CODEX_HOME isolates the run,
                      still record agent paths in the host-wide file GUI-launched
                      peer reads (skipped by default)
  --json              machine-readable plan
`,
	"apply": `usage: peer-setup apply --plan <path> [--receipt <path>] [--allow-drift]
                        [--payload <dir>] [--codex-tree <dir>] [--json]

Execute exactly a frozen plan artifact. Changes this machine and writes
a receipt, including when an attempted apply fails or refuses.

  --plan <path>       the frozen plan to execute (required); refused if it is
                      a link, or another user owns it or can change it
  --receipt <path>    receipt destination
                      (default: ~/.peerrobots/setup-receipt.json)
  --allow-drift       allow detection to differ from the frozen plan
  --payload <dir>     host-neutral plugin payload; overrides
                      $PEER_PLUGIN_PAYLOAD, an enclosing checkout's
                      plugin/payload, then the embedded copy
  --codex-tree <dir>  Codex marketplace tree; overrides $PEER_CODEX_TREE,
                      integrations/codex, then the embedded copy
  --json              machine-readable receipt

A flag or environment override naming a missing directory is an error.
`,
	"verify": `usage: peer-setup verify [--preset <name>] [--receipt <path>] [--json]

Check this machine's capabilities and write a receipt of the methods,
commands, and outcomes. Runs the capabilities it checks.

  --preset <name>     standalone | claude | codex | all-hosts
                      (default: whatever detect recommends here)
  --receipt <path>    receipt destination
                      (default: ~/.peerrobots/setup-receipt.json); a receipt
                      apply wrote there is kept, not replaced
  --json              machine-readable receipt

An unhealthy or unauthorized capability returns exit 5.
`,
	"journey": `usage: peer-setup journey

Choose a preset in the terminal and preview its plan. Changes nothing.
The same plan without a terminal:

  peer-setup plan --preset <name> --out "$HOME/.peerrobots/plan.json"

Without a terminal it exits 2.
`,
	"uninstall": uninstallUsage,
	"ubuntu":    ubuntuUsage,
	"windows":   windowsUsage,
	"apparmor":  apparmorUsage,
	"version": `usage: peer-setup version [--json]
       peer-setup --version [--json]

Print this tool's build stamp.

  --json              compact machine-readable build report (also used
                      by make install to check the staged binary)
`,
	"help": `usage: peer-setup help [verb]

Show the verb index, or one verb's page. A verb's --help and -h show the
same page on stdout with exit 0, without running the verb.
`,
}

func usage(w *os.File) {
	fmt.Fprint(w, `usage: peer-setup <verb> [flags]

In a terminal, peer-setup alone runs guide.

Verbs:
  guide       set up peer here, one question at a time
  journey     choose a preset in a terminal and preview its plan
  detect      report this machine's platform, runtime, and host bridges
  plan        freeze an install plan to an artifact
  apply       execute a frozen plan and write a receipt
  verify      probe capabilities and write a receipt
  uninstall   preview removal; --apply performs it
  ubuntu      Ubuntu, Debian and WSL: check and set up what the sandboxes need
  windows     Windows: keep saved variables from sandboxed programs
  apparmor    preview, install or remove only the AppArmor profile
  version     print the build stamp (--version is an alias)
  help        show this index or one verb's page

peer-setup help <verb>
`)
}

func runHelp(args []string, stdout, stderr *os.File) int {
	if len(args) == 0 {
		usage(stdout)
		return exitOK
	}
	if len(args) != 1 {
		fmt.Fprintln(stderr, "peer-setup: help: expected at most one verb")
		return exitUsage
	}
	page, ok := setupHelpPages[args[0]]
	if !ok {
		return unknownVerb(args[0], stderr)
	}
	fmt.Fprint(stdout, page)
	return exitOK
}

// A help-looking value is still data: --plan --help names an artifact.
// Skip consumed values before deciding whether this is a help request.
func hasHelpFlag(args []string) bool {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--help", "-h":
			return true
		case "--preset", "--out", "--plan", "--receipt", "--payload", "--codex-tree", "--reset-scope":
			i++
		}
	}
	return false
}

func unknownVerb(verb string, stderr *os.File) int {
	fmt.Fprintf(stderr, "peer-setup: unknown verb %q", verb)
	if s := suggestSetupVerb(verb); s != "" {
		fmt.Fprintf(stderr, "; did you mean %q?", s)
	}
	fmt.Fprintln(stderr)
	return exitUsage
}

func suggestSetupVerb(typed string) string {
	typed = strings.ToLower(typed)
	best, bestDist := "", int(^uint(0)>>1)
	for _, candidate := range setupVerbNames {
		if len(typed) >= 2 && strings.HasPrefix(candidate, typed) {
			return candidate
		}
		a, b := []rune(typed), []rune(candidate)
		row := make([]int, len(b)+1)
		for j := range row {
			row[j] = j
		}
		for i, char := range a {
			prev := row[0]
			row[0] = i + 1
			for j, other := range b {
				cost := 0
				if char != other {
					cost = 1
				}
				old := row[j+1]
				row[j+1] = min(row[j]+1, min(row[j+1]+1, prev+cost))
				prev = old
			}
		}
		if d := row[len(b)]; d < bestDist {
			best, bestDist = candidate, d
		}
	}
	if bestDist > len(typed)/3+1 {
		return ""
	}
	return best
}
