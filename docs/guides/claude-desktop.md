# peer in Claude Desktop

*Experimental. Adds peer's MCP tools (`peer_ask`, `peer_status`, `peer_result`,
`peer_steer`, `peer_judge`, `peer_doctor`, `peer_ack`, `peer_access`) to the Claude desktop app through
the `peer.mcpb` extension.*

The extension contains no peer binary: it runs the `peer` you installed as
`peer mcp-serve`, so the two cannot drift apart. That means the steps are in
this order:

1. **Install peer** from the release packages or from source
   ([Install](../install.md)). Note the absolute path the installer printed.
2. **Install and sign in to at least one agent CLI**
   ([Seats](../../README.md#seats)), then run `peer doctor` until it exits 0.
3. **Record agent locations for GUI apps.** Claude Desktop does not inherit
   your shell `PATH`, so peer needs the absolute path of each agent CLI:

   ```sh
   peer-setup plan --preset standalone --out "$HOME/.peerrobots/plan.json" &&
     peer-setup apply --plan "$HOME/.peerrobots/plan.json" --receipt "$HOME/.peerrobots/desktop-receipt.json"
   peer-setup detect             # read-only; includes a claude-desktop line
   ```

4. **Install the extension.** Get `peer.mcpb` from the same release as your
   peer (an older peer than the extension is refused). Check it against
   `SHA256SUMS`, then double-click it or drag it onto Claude Desktop →
   Settings → Extensions.
5. **Set Project folders** in the extension's settings: the folders peer may
   work in. Each ask is saved in its folder's `.peerrobots/`. Until at least
   one is set, the extension offers a single tool, `peer_setup_needed`, that
   says where to add one.
6. **Optional:** set **peer executable** if peer is not in `~/.local/bin`
   (macOS/Linux) or `%LOCALAPPDATA%\PeerRobots\bin` (Windows).
7. **Check it:** in a new Desktop chat, ask Claude to run `peer_doctor`. Then
   ask for a second opinion from an agent that `peer_doctor` lists as ready.

Details, including how a call picks between several project folders, are in
the [Claude Desktop extension README](../../integrations/claude-desktop/README.md).

**Recovery**

| Symptom | Do this |
|---|---|
| only `peer_setup_needed` is listed | call it: it names the missing piece (peer not found, peer too old, or no project folder) |
| an agent is "not installed" in Desktop but works in your terminal | rerun step 3; GUI apps cannot see your shell `PATH` |
| macOS blocks the extension or binary | see the unsigned-binary note under [Install](../install.md) |
