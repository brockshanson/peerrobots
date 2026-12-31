# Removing peer

Do these in order. The steps before the last use `peer-setup`, which the last one
removes.

On macOS or Linux, use the directory reported at install time
(`$HOME/.local/bin` by default):

```sh
bindir="${BINDIR:-$HOME/.local/bin}"
```

## 1. Remove it from your agents

Skip this if you never added peer to an agent with `peer-setup`. Claude Desktop is at the end of
this step.

`peer-setup uninstall` removes only what one setup receipt lists, and each app you
set up has its own. Run the commands for each app you used. Without `--apply` they
only show what would be removed:

```sh
peer-setup uninstall --receipt "$HOME/.peerrobots/claude-receipt.json"            # Claude Code
peer-setup uninstall --receipt "$HOME/.peerrobots/claude-receipt.json" --apply

peer-setup uninstall --receipt "$HOME/.peerrobots/codex-receipt.json"             # Codex
peer-setup uninstall --receipt "$HOME/.peerrobots/codex-receipt.json" --apply
```

If you set up every app at once with `--preset all-hosts`, use
`$HOME/.peerrobots/all-hosts-receipt.json` instead. If you ran `apply` without
`--receipt`, leave it out here too.

`cannot read the apply receipt` means there is no receipt at that path, not that
nothing is installed. If yours is gone, run the `plan` and `apply` commands in the
[Claude Code](guides/claude-code.md) or [Codex](guides/codex.md) guide again to
write a new one, then uninstall.

If a plugin folder has files setup didn't write, or files that changed since
setup, uninstall keeps the folder, keeps the receipt and exits 5. Move your files
out and run it again, or add `--force` to delete the folder with your changes in
it. A folder the receipt doesn't list is always kept, even with `--force`. That
happens when `HOME`, `CLAUDE_CONFIG_DIR` or `CODEX_HOME` differs from when you ran
setup.

If you changed files in the folder and then ran setup again, it saved a copy under
`~/.peerrobots/replaced/` before it replaced them. Uninstall leaves that copy
alone.

For Claude Code and Codex, uninstall first asks the host to forget the plugin,
then deletes the files, and records what the host reported:

```
bridge.claude  absent  applied  functional
    removed …/plugins/peerrobots (was 14249 bytes, sha256:d5bf19617363);
    ran `claude plugin uninstall peer@peerrobots --scope user`,
        `claude plugin marketplace remove peerrobots`;
    Claude Code now reports peer@peerrobots absent
```

A removal command's exit code proves nothing either way (both hosts exit
non-zero on a correct no-op, and codex can exit 0 on a removal it did not
perform), so uninstall decides from a follow-up `plugin list`. If the host still
lists the plugin, uninstall keeps the files and fails that entry. For `agy`,
and for any host CLI not on `PATH`, finish and confirm by hand:

```sh
claude plugin disable peer@peerrobots      # keep it installed, stop loading it
claude plugin uninstall peer@peerrobots
codex plugin remove peer@peerrobots
claude plugin list --json                  # confirm
codex plugin list --json                   # confirm
```

Claude Desktop: remove the extension under Settings → Extensions.

`peer-setup uninstall` never touches the `peer` binary or your provider
logins, and it reports the MCP registration rather than reversing it.

Re-run `peer-setup plan` after any host change. A frozen plan refuses drift by
default, so a plan written before you changed the host fails safely rather
than applying stale steps.

## 2. Undo the Ubuntu setup

Unload the AppArmor profile and delete it, then delete the root-owned copies of `agy` and
`bubblewrap`:

```sh
sudo apparmor_parser -R /etc/apparmor.d/peerrobots-userns &&
  sudo rm -f /etc/apparmor.d/peerrobots-userns
sudo rm -f /usr/local/libexec/peerrobots/agy
sudo rm -f /usr/local/libexec/peerrobots/bwrap
```

peer then goes back to the `agy` on your `PATH`. Remove `PEER_AGY_BIN` from the
environment that launched peer if it named that copy. The `bubblewrap` and
`socat` packages stay; `sudo apt-get remove bubblewrap socat` removes them if nothing
else needs them.

## 3. Undo the Windows setup

If you ran `peer-setup windows`, put your saved variables back before you delete
`peer-setup`. Otherwise your programs lose them at the next sign-in. Step 1 already
did this if nothing else of peer's was set up, and says so either way:

```powershell
peer-setup windows --undo
```

## 4. Remove or roll back the programs

**Don't go back to v1.0.0 from a later release.** It can't read the jobs saved since,
shows finished panel answers as failed, and can refuse new asks in that project. Go
back to v1.0.1, which shows those jobs but doesn't change them. If your backup is
v1.0.0, install the v1.0.1 package instead of restoring it.

To go back to the previous version instead of uninstalling, restore both
backups as a pair:

```sh
test -f "$bindir/peer.prev" && test -f "$bindir/peer-setup.prev" &&
  mv -f "$bindir/peer.prev" "$bindir/peer" &&
  mv -f "$bindir/peer-setup.prev" "$bindir/peer-setup"
```

If backups are unavailable, install the previous release package. To uninstall,
remove the programs and their backups:

```sh
rm -f "$bindir/peer" "$bindir/peer-setup" "$bindir/peer.prev" "$bindir/peer-setup.prev"
```

For native Windows, remove `peer.exe` and `peer-setup.exe` from the install
directory or run the previous release's installer to roll back.

Jobs that a newer peer saved stay readable after you go back: `peer status` and
`peer result` show them. Commands that would change one, such as `peer nudge`,
`peer ack` or `peer hire land`, stop and say that a newer peer saved it. v1.0.0
can't read those jobs and refuses new asks beside them, so go back to v1.0.1 or
later.

Removing the binaries leaves per-repository records in place:
`.peerrobots/` (and `.agents/events/` from older releases) holds what you asked
and what it cost. It also leaves the per-user config and state locations.
Delete those yourself if you mean to.

Stored agent CLIs are locked, so unlock them before you delete them. If you set
`XDG_DATA_HOME`, do the same for `$XDG_DATA_HOME/peerrobots/seats`:

```sh
# macOS
chflags -R nouchg "$HOME/Library/Application Support/peerrobots/seats"
rm -rf "$HOME/Library/Application Support/peerrobots/seats"
# Linux
chmod -R u+w "$HOME/.local/share/peerrobots/seats"
rm -rf "$HOME/.local/share/peerrobots/seats"
```
