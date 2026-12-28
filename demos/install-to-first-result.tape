# install-to-first-result.tape
#
# Renders demos/out/install-to-first-result.gif.
#
# PRECONDITION: bash demos/build-fixture.sh   (see demos/README.md)
# The tape mutates nothing outside its configured PEER_DEMO_ROOT and reaches no
# network.
#
#   bash demos/build-fixture.sh && bash demos/verify.sh && bash demos/render.sh
#
# Every command below runs for real, against the sandbox that script built: a
# clean checkout of the latest release tag, a fixture HOME, and a PATH with only
# go / git / make / peer / peer-setup and the stub codex seat.

Output demos/out/install-to-first-result.gif

Set Shell bash
Set FontSize 14
Set Width 1500
Set Height 620
Set Padding 22
Set TypingSpeed 20ms

# --- hidden setup: enter the sandbox, undo any previous render's install -----
Hide
Type `source "$PEER_DEMO_ROOT/env.sh"`
Enter
Type `rm -f "${PEER_DEMO_ROOT:?}/bin/peer.prev"; rm -rf "${PEER_DEMO_ROOT:?}/project"; mkdir -p "${PEER_DEMO_ROOT:?}/project"; cd "${PEER_DEMO_ROOT:?}/src"`
Enter
Type `export PEERROBOTS_DIR="${PEER_DEMO_ROOT:?}/project/.peerrobots"`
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

# --- 1. what you install from: a clean checkout of a release tag -------------
Type `git describe --tags && git status --porcelain --untracked-files=no | wc -l`
Enter
Sleep 5s
Hide
Type `clear`
Enter
Show

# --- 2. the only supported installer ----------------------------------------
Type `make install BINDIR=$PEER_DEMO_ROOT/bin`
Enter
Sleep 14s
Hide
Type `clear`
Enter
Show

Type `peer version`
Enter
Sleep 5s
Hide
Type `clear`
Enter
Show

# --- 3. first result, from an empty project directory -----------------------
Type `cd $PEER_DEMO_ROOT/project`
Enter
Type `peer ask codex 'Review internal/fetch/retry.go for correctness bugs. Two findings maximum.'`
Enter
Sleep 12s
Hide
Type `clear`
Enter
Show

# --- 4. the answer is not the only thing it left behind ---------------------
Type `peer status --all`
Enter
Sleep 8s
Hide
Type `clear`
Enter
Show

Type `sed -n '/"usage"/,/},/p' .peerrobots/envelopes/*/1.json`
Enter
Sleep 8s
Hide
Type `clear`
Enter
Show

# --- 5. and what this machine does NOT have, said out loud ------------------
# peer-setup is UNRELEASED — `make install`, the installer the README
# documents, builds only ./cmd/peer, so no release ships this binary. It was
# built from the branch tip by build-fixture.sh, and detect is read-only.
Type `peer-setup detect`
Enter
Sleep 12s
