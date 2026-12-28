package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type sessionHookCase struct {
	name     string
	setup    func(t *testing.T) (registryRoot, logDir string)
	wantLine string // substring the single line must contain; "" means no output at all
}

func sessionHookCases() []sessionHookCase {
	return []sessionHookCase{
		{
			name: "open engagement",
			setup: func(t *testing.T) (string, string) {
				return reconcileFixture(t, map[string]registry.State{
					"eng_samp0023_live": registry.StateInvoking,
					"eng_samp0023_done": registry.StateIdle,
				})
			},
			wantLine: "eng_samp0023_live",
		},
		{
			name: "nothing open",
			setup: func(t *testing.T) (string, string) {
				return reconcileFixture(t, map[string]registry.State{"eng_samp0023_done": registry.StateIdle})
			},
		},
		{
			name: "empty registry",
			setup: func(t *testing.T) (string, string) {
				return reconcileFixture(t, nil)
			},
		},
		{
			name: "unreadable registry",
			setup: func(t *testing.T) (string, string) {
				root := t.TempDir()
				notADir := filepath.Join(root, "registry")
				if err := os.WriteFile(notADir, []byte("not a registry"), 0o644); err != nil {
					t.Fatal(err)
				}
				return notADir, filepath.Join(root, "events")
			},
		},
	}
}

func TestSessionHook_SilentRulesInTheBinary(t *testing.T) {
	for _, tc := range sessionHookCases() {
		t.Run(tc.name, func(t *testing.T) {
			registryRoot, logDir := tc.setup(t)
			t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
			t.Setenv("PEERROBOTS_LOG_DIR", logDir)

			stdout, stderr := withFakeStdio(t, t.TempDir(), "")
			if got := runStatus([]string{"--session-hook"}, stdout, stderr); got != exitOK {
				t.Fatalf("exit = %d, want exitOK", got)
			}
			if errOut := readFile(t, stderr.Name()); errOut != "" {
				t.Fatalf("--session-hook wrote stderr: %q", errOut)
			}
			lines := nonEmptyLines(readFile(t, stdout.Name()))
			if tc.wantLine == "" {
				if len(lines) != 0 {
					t.Fatalf("want silence, got %q", lines)
				}
				return
			}
			if len(lines) != 1 || !strings.Contains(lines[0], tc.wantLine) {
				t.Fatalf("want exactly one line naming %q, got %q", tc.wantLine, lines)
			}
		})
	}
}

func TestSessionHook_RefusalsStaySilent(t *testing.T) {
	registryRoot, logDir := reconcileFixture(t, map[string]registry.State{"eng_samp0023_live": registry.StateInvoking})
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", logDir)
	for _, args := range [][]string{
		{"--session-hook", "--json"},
		{"--session-hook", "--all"},
		{"--session-hook", "eng_samp0023_live"},
	} {
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		if got := runStatus(args, stdout, stderr); got != exitOK {
			t.Fatalf("runStatus(%v) exit = %d, want exitOK", args, got)
		}
		if out, errOut := readFile(t, stdout.Name()), readFile(t, stderr.Name()); out != "" || errOut != "" {
			t.Fatalf("runStatus(%v) spoke: stdout=%q stderr=%q", args, out, errOut)
		}
	}
}
