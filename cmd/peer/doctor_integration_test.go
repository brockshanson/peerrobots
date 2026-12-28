package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

func TestDoctorReachableCLIAndAskCompatibility(t *testing.T) {
	root := doctorFixture(t)
	invoke := func(args ...string) (int, string) {
		out, errout := withFakeStdio(t, t.TempDir(), "")
		code := run(args, out, errout)
		if got := readFile(t, errout.Name()); got != "" {
			t.Fatalf("dispatch diagnostics %q", got)
		}
		return code, readFile(t, out.Name())
	}
	code, text := invoke("doctor", "--json")
	var report doctorReport
	if code != 8 || json.Unmarshal([]byte(text), &report) != nil || report.Schema != "doctor.v1" || report.Ready || len(report.Seats) != len(seats.Default().Names()) {
		t.Fatalf("doctor dispatch %d %s", code, text)
	}
	doctorReadyCodex(t, root, "codex")
	code, text = invoke("doctor", "--json")
	if code != 0 || json.Unmarshal([]byte(text), &report) != nil || !report.Ready {
		t.Fatal("optional seats absent not ready")
	}
	for _, args := range [][]string{{"doctor", "--help"}, {"help", "doctor"}} {
		code, text = invoke(args...)
		if code != 0 || !strings.Contains(text, "Makes no model call") || !strings.Contains(text, "8 otherwise") {
			t.Fatal("doctor help not wired", args)
		}
	}
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		script, err := completionScript(shell)
		if err != nil || !strings.Contains(script, "doctor") || !strings.Contains(strings.Join(candidatesFor("doctor"), " "), "--json") {
			t.Fatal("completion doctor flags", shell)
		}
	}
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"doctor", "--live"}, out, errout); code != 2 || readFile(t, out.Name()) != "" {
		t.Fatal("doctor usage contract")
	}
	_, askHelp := invoke("help", "ask", "--long")
	if !strings.Contains(askHelp, "PEER_ASK_TIMEOUT") || !strings.Contains(askHelp, "--timeout") {
		t.Fatal("ask timeout contract regressed")
	}
}
