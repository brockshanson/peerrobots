# 0032. Claude alone may receive its own sign-in token

## Context

`claude auth login` keeps a sign-in in the Keychain or in a file. A container, a CI job
or a server reached over SSH often has neither. For those, `claude setup-token` makes a
token for a Claude subscription, which Claude reads from `CLAUDE_CODE_OAUTH_TOKEN`.
[0005](0005-seat-environment-allowlist.md) dropped that variable with every other
credential, so peer could not run Claude there.

## Decision

**One credential may reach one agent.** `CLAUDE_CODE_OAUTH_TOKEN` is on Claude's allowlist,
and is the only exception in the last check before any agent starts. Every other
credential is still refused for Claude, and this one is still refused for every other
agent.

**The token is used whenever it is set,** also when you signed in with `claude auth login`.
That is Claude's own order, so `claude` and `peer ask claude` use the same account.
`peer doctor` says when the token is used, and a result's `auth_source` is
`env_oauth_token` instead of `claude_config_login`.

**Only a whole setup token passes. peer drops any other value and says so.** Claude 2.1.358
signs in with an API key in this variable without a word, even behind an invisible
character, and API keys are billed per call. So peer accepts one shape, `sk-ant-oat` and
then letters, digits, `-` and `_`, rather than refusing the ones it knows to be wrong. That
also catches a token that was pasted with a line break. The ask, its saved answer, a failed
sign-in, a hire's verdict and doctor say that the value was ignored, and never show any of
it. An empty value counts as not set. If Anthropic changes the shape, peer needs an update.

**Four launches get it:** the ask, the sign-in check before it, doctor's sign-in
check, and the Claude that judges a hire. The judge has no tools. `peer-setup` still runs
each agent's version and plugin commands, and `peer seat` its version command, with your whole environment, as it did before. No
model runs there.

**peer's own check of Claude's limits gets a made-up token.** One half of that check runs
Claude without limits, to prove that each attempt would work without them. A command run
there read the variables of the Claude that started it.

**What Claude prints is searched for the token before peer keeps any of it.** Claude has
not been seen to print one.

## Consequences

Claude's own process holds a credential that it used to read from the Keychain or a file.
Its tools are `Read`, `Glob` and `Grep`, limited to the job's folder. On Linux, with
Claude 2.1.358, a made-up token and a scripted model, they could not read it through
`/proc/self/environ` or a link to it. That has to be measured again with a real model, and
on macOS and Windows, where the tools were not tried.

Hooks set by a company's managed policy still run beside Claude. Claude keeps the token out
of their variables, but on Linux a hook can read the variables of the Claude that started
it.

Claude keeps the token from the commands it starts. So a `peer` that Claude Code itself runs
does not see the token which that Claude Code signed in with.

doctor checks that a token is set, not that Anthropic still accepts it. An expired one fails
the ask, and the error names the variable.

## Change on 2026-12-30: hires

Accepted, together with [0038](0038-claude-hire.md).

**A Claude hire is a fifth launch that gets the token.** It is the only
way a hire signs in, so that peer can close Claude's saved sign-in to Claude itself. Unlike an ask, a hire runs commands, so more could reach the token. The check
before each job therefore looks for it in a command's variables, in Claude's own process
and through Claude's `Read` tool, and the job stops if any of them finds it.
