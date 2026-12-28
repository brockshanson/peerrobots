<!--
Title: imperative, at most 72 characters, no tracker ids. With squash merge it
becomes the commit subject, so write it the way you want it in `git log`.
A person writes the title and the one-line summary below, even when an agent
wrote the change. Everything an agent wrote goes in the details block.
-->

**Summary:** <!-- one line, by a person: what changes for someone using peer -->

### Before / after

<!-- For a visible change: CLI output, help text, the MCP surface, docs. Paste
the terminal output or a screenshot in each cell. Delete this section when
nothing visible changes. -->

| Before | After |
|---|---|
|  |  |

<!-- Prototype or demo, if one exists and is PUBLIC. A private claude.ai link
is a dead link to everyone else, so leave it out. -->
**Prototype:**

### How it was checked

- [ ] `go test ./...`
- [ ] `npm test` (when JS or shell changed)
- [ ] Ran it by hand: <!-- the command and what you saw -->

<details>
<summary>Agent notes</summary>

<!-- An agent's full description goes here: approach, files touched,
alternatives rejected, open questions. Reviewers expand it when they need it. -->

</details>

Refs: <!-- issue or discussion link, if any -->
