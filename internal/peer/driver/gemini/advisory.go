package gemini

import (
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

var _ driver.FenceAdvisor = (*Driver)(nil)

// FenceAdvisory implements driver.FenceAdvisor. Only the hire posture gets
// text: the ask posture denies the shell outright and has no worktree to
// advise about, so a seat there has nothing to do differently.
func (d *Driver) FenceAdvisory(req fence.Request) string {
	if !d.cfg.WorkspaceWrite {
		return ""
	}
	return geminiFenceAdvisoryText
}

const geminiFenceAdvisoryText = `FENCE ADVISORY — agy sandbox, and one failure mode that ends your run.

You are running under ` + "`agy --sandbox`" + ` with an empty permission allowlist and
a config directory this tool wrote for this engagement. Two kinds of denial
can happen to you and they behave completely differently.

1. SANDBOX DENIALS — recoverable, keep working.
   Shell commands that write outside your working directory (including
   $HOME), reach the network, or connect to a local port fail with
   "operation not permitted" or a connection error. The command fails; your
   run does NOT. This is the fence, not a bug in the repo and not something
   to route around. Report what was denied and carry on with the rest.

2. TOOL PERMISSION DENIALS — TERMINAL, avoid them.
   A tool call needing a permission that is not granted does not fail
   gracefully: your entire run ends immediately, mid-task, and your work is
   lost. There is no user to approve anything, because you are running
   headless.

   The one you will hit: write_to_file. It cannot write into your working
   directory at all under this configuration — every call is refused and
   your run ends there.

   WRITE FILES WITH THE SHELL INSTEAD. Redirection, sed, tee, and zsh
   heredocs all work normally inside your working directory. Shells that
   ignore TMPDIR for here-documents are covered for zsh via TMPPREFIX. On
   macOS, Apple's /bin/bash and /bin/sh 3.2 still write heredoc temp files to
   /tmp, which is denied, so there use zsh, printf, or a file under $TMPDIR
   instead of a heredoc in /bin/sh scripts. Reading files is fine.

What you have: read and write anywhere inside your working directory (via
the shell), git operations against remotes inside it, and a Go build cache
inside the worktree at .peer-tmp/go-build. Go temporary files are at
.peer-tmp/go-tmp; the first Go test can be slow while that cache is cold.

What you do not have: any write outside your working directory, network
access, local ports and services, and the shared beads ledger — record bead
changes in the intent file named in your brief and the orchestrator will
apply them.

`
