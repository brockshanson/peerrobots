# peer-status-tour.tape
#
# Renders demos/out/peer-status-tour.gif.
#
# PRECONDITION: bash demos/build-fixture.sh   (see demos/README.md)
#
#   bash demos/build-fixture.sh && bash demos/verify.sh && bash demos/render.sh
#
# This peer-status tour is the canonical engagement read model that
# docs/design/peer-arrival-and-cockpit.md says the TUI must share rather than
# reinvent. TUI v2 is not built, and `peer-tui` in this tree is the superseded
# event viewer, so it is deliberately not toured. See demos/README.md,
# "What this tour is not".
#
# The ledger it reads is /tmp/peer-demo/peer-status: three engagements the real
# binary produced against a stub seat, then frozen onto fixed ids and one
# fixed instant. Nothing here is hand-authored JSON.

Output demos/out/peer-status-tour.gif

Set Shell bash
Set FontSize 14
Set Width 1500
Set Height 520
Set Padding 22
Set TypingSpeed 20ms

Hide
Type `source "$PEER_DEMO_ROOT/env.sh"`
Enter
Type `cd "$PEER_DEMO_ROOT/peer-status"`
Enter
Type `export PEERROBOTS_DIR="$PEER_DEMO_ROOT/peer-status/.peerrobots"`
Enter
Type `clear`
Enter
Sleep 1s
Show

# The command is hidden but its dim output travels with the GIF.
Hide
Type `clear && printf '\033[2mdemo environment -- provider calls stubbed\033[0m\n'`
Enter
Sleep 3s
Show

# --- 1. NEEDS YOU / ACTIVE ---------------------------------------------------
# No flags: open and errored rows only. Finished history is not attention.
Type `peer status`
Enter
Sleep 8s
Hide
Type `clear`
Enter
Show

# --- 2. RECENT: --all widens it to the history -------------------------------
Type `peer status --all`
Enter
Sleep 8s
Hide
Type `clear`
Enter
Show

# --- 3. Detail on the row that needs a human: a worker that vanished ---------
Type `peer status eng_01k7m4h2000000000000000run`
Enter
Sleep 10s
Hide
Type `clear`
Enter
Show

# --- 4. Detail on the one that finished, in SBAR order -----------------------
Type `peer status eng_01k7m4h0000000000000000ask`
Enter
Sleep 10s
Hide
Type `clear`
Enter
Show

# --- 5. The same read model, machine-readable, for scripts and hosts ---------
Type `peer status eng_01k7m4h0000000000000000ask --json | head -24`
Enter
Sleep 10s
Hide
Type `clear`
Enter
Show

# --- 6. Spend, by seat -------------------------------------------------------
Type `peer ledger seats`
Enter
Sleep 9s
