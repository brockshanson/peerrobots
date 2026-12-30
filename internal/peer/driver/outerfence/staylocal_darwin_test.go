package outerfence

import (
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

func TestStayLocalLeavesOnlyThisComputer(t *testing.T) {
	root := codexFixture(t)
	user := filepath.Join(root, "user")
	wrap, err := CodexMain{Program: "/bin/bash", Helper: "/bin/date", Worktree: filepath.Join(root, "work"), UserHome: user,
		CodexHome: filepath.Join(user, ".codex"), SignIn: filepath.Join(user, ".codex", "auth.json")}.Wrap(root)
	if err != nil {
		t.Fatal(err)
	}
	var ports [2]int
	for i := range ports {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		ports[i] = l.Addr().(*net.TCPAddr).Port
	}
	local, err := StayLocal(wrap, ports[0])
	if err != nil {
		t.Fatal(err)
	}
	dial := func(port int) string { return fmt.Sprintf("exec 3<>/dev/tcp/127.0.0.1/%d && echo OK", port) }
	const away = "( exec 3<>/dev/udp/192.0.2.1/443 && echo OK ) 2>&1"
	if out := fencedShell(t, wrap, root, away); !strings.Contains(out, "OK") {
		t.Fatalf("control: the job's own fence refused it: %s", out)
	}
	if out := fencedShell(t, local, root, away); strings.Contains(out, "OK") || !strings.Contains(out, "not permitted") {
		t.Errorf("another computer was reached: %s", out)
	}
	if out := fencedShell(t, local, root, dial(ports[0])); !strings.Contains(out, "OK") {
		t.Errorf("the scripted model was refused: %s", out)
	}
	if out := fencedShell(t, wrap, root, dial(ports[1])); !strings.Contains(out, "OK") {
		t.Errorf("control: another port: %s", out)
	}
	if out := fencedShell(t, local, root, dial(ports[1])); strings.Contains(out, "OK") {
		t.Errorf("another port on this computer was reached: %s", out)
	}
	if out := fencedShell(t, local, root, "read x < "+shelltext.POSIX(user+"/f")+" && echo OK"); strings.Contains(out, "OK") {
		t.Error("the other rules were lost")
	}
	for _, wrap := range [][]string{nil, {"-f"}, {"-f", filepath.Join(root, "none")}} {
		if _, err := StayLocal(wrap); err == nil {
			t.Errorf("%q: no error", wrap)
		}
	}
}
