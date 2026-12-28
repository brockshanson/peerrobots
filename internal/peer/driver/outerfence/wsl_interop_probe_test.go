package outerfence

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

// TestWSLInteropProbe is deliberately opt-in: it executes cmd.exe, but only
// after proving each Peer argv both starts a Linux program and reaches Windows
// when its WSL socket guard is omitted.
func TestWSLInteropProbe(t *testing.T) {
	if os.Getenv("PEER_TEST_WSL_INTEROP_PROBE") != "1" {
		t.Skip("set PEER_TEST_WSL_INTEROP_PROBE=1 on WSL2 to run the interop escape probe")
	}
	if info := wsl.Current(); !info.Detected {
		t.Fatal("PEER_TEST_WSL_INTEROP_PROBE=1 requires a WSL2 host")
	}
	cmd, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Fatal("cmd.exe must be reachable for the WSL positive control: ", err)
	}
	control, err := exec.Command(cmd, "/c", "echo peer-interop-escape").CombinedOutput()
	if err != nil || !strings.Contains(string(control), "peer-interop-escape") {
		t.Fatalf("unfenced positive control did not reach Windows: %v %q", err, control)
	}
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		t.Fatal("bwrap is required for the WSL interop probe: ", err)
	}
	for _, tc := range []struct {
		name string
		argv func(string, bool) []string
	}{
		{"write fence", func(program string, guarded bool) []string {
			return LinuxWriteFenceArgvWithWSL([]string{t.TempDir()}, nil, nil, program, guarded)
		}},
		{"inherited-root fence", func(program string, guarded bool) []string {
			return LinuxBwrapArgvWithWSL(nil, nil, program, guarded)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			linuxOutput, linuxErr := exec.Command(bwrap, append(tc.argv("/bin/echo", true), "peer-fence-ok")...).CombinedOutput()
			if linuxErr != nil || !strings.Contains(string(linuxOutput), "peer-fence-ok") {
				t.Fatalf("guarded peer argv could not start /bin/echo: %v %q", linuxErr, linuxOutput)
			}

			maskedOutput, maskedErr := exec.Command(bwrap, append(tc.argv(cmd, true), "/c", "echo peer-interop-escape")...).CombinedOutput()
			if maskedErr == nil || !strings.Contains(string(maskedOutput), "UtilConnectUnix") {
				t.Fatalf("guarded peer argv did not fail at WSL interop: %v %q", maskedErr, maskedOutput)
			}

			unmaskedOutput, unmaskedErr := exec.Command(bwrap, append(tc.argv(cmd, false), "/c", "echo peer-interop-escape")...).CombinedOutput()
			if unmaskedErr != nil || !strings.Contains(string(unmaskedOutput), "peer-interop-escape") {
				t.Fatalf("peer argv without WSL masks did not reach Windows: %v %q", unmaskedErr, unmaskedOutput)
			}
		})
	}
}
