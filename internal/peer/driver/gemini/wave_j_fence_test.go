package gemini

import (
	"encoding/json"
	"errors"
	codexdriver "github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestWaveJGeminiServicesDisclosure(t *testing.T) {
	if runtime.GOOS == "darwin" {
		codex, err := codexdriver.New(codexdriver.Config{VersionProbe: func() string { return "codex-cli 0.162.1" }}).Fence(fence.Request{fence.SlatFS: "readonly", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
		if err != nil {
			t.Fatal(err)
		}
		cs := codex[fence.SlatServices]
		if cs.Enforcement != fence.Enforced || !strings.Contains(cs.Summary, "Unix sockets") || strings.Contains(cs.Summary, "unmeasured") || !strings.Contains(cs.How, "AF_UNIX") {
			t.Fatalf("Codex measured control changed: %+v", cs)
		}
		if cs.Summary == geminiServicesText.summary {
			t.Fatal("distinct service scope rendered identically")
		}
	}
	for _, write := range []bool{false, true} {
		c := deriveGeminiCeiling(agyVersionMeasured, fenceVerdict{Verified: true}, write, shippedPlatform)
		s := c[fence.SlatServices]
		if s.Enforcement != fence.Enforced {
			t.Fatalf("enforcement changed: %v", s)
		}
		for _, text := range []string{s.Summary, s.How} {
			if !strings.Contains(text, "AF_UNIX") || !strings.Contains(text, "outside") || !strings.Contains(text, "TCP") {
				t.Fatalf("missing measured scope: %q", text)
			}
		}
		blob, err := json.Marshal(struct {
			Summary string `json:"summary"`
			How     string `json:"how"`
		}{s.Summary, s.How})
		if err != nil || !strings.Contains(string(blob), "inside the worktree is not covered") {
			t.Fatalf("JSON disclosure: %s %v", blob, err)
		}
		for _, err := range fence.CheckProfileText(fence.SlatServices, s) {
			t.Error(err)
		}
	}
}

func TestWaveJScopedMCPClosure(t *testing.T) {
	cases := []string{"shipped", "registry", "dangling registry", "registry directory", "symlink config", "dangling config", "unreadable config", "file config", "symlink root"}
	for _, mode := range []fenceMode{fenceReadOnly, fenceWorkspaceWrite} {
		for _, name := range cases {
			t.Run(name+map[fenceMode]string{fenceReadOnly: "/ask", fenceWorkspaceWrite: "/hire"}[mode], func(t *testing.T) {
				ws := t.TempDir()
				realHome := t.TempDir()
				realRegistry := filepath.Join(realHome, mcpRegistryRelPath)
				if err := os.MkdirAll(filepath.Dir(realRegistry), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(realRegistry, []byte(`{"mcpServers":{"ambient":{}}}`), 0600); err != nil {
					t.Fatal(err)
				}
				sh, err := newScopedHome(mode, realHome, ws)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(sh.Close)
				config := filepath.Join(sh.Root, ".gemini", "config")
				registry := filepath.Join(sh.Root, mcpRegistryRelPath)
				if err := os.MkdirAll(config, 0700); err != nil {
					t.Fatal(err)
				}
				switch name {
				case "registry":
					err = os.WriteFile(registry, []byte(`{"mcpServers":{"remote":{"serverUrl":"https://example.invalid/mcp"}}}`), 0600)
				case "dangling registry":
					requireGeminiSymlink(t, filepath.Join(t.TempDir(), "missing"), registry)
				case "registry directory":
					err = os.Mkdir(registry, 0700)
				case "symlink config", "dangling config":
					if err = os.RemoveAll(config); err != nil {
						t.Fatal(err)
					}
					target := t.TempDir()
					if name == "dangling config" {
						target = filepath.Join(target, "missing")
					}
					requireGeminiSymlink(t, target, config)
				case "unreadable config":
					if runtime.GOOS == "windows" {
						previous := mcpReadDir
						mcpReadDir = func(path string) ([]os.DirEntry, error) {
							if path == config {
								return nil, errors.New("fixture access denied")
							}
							return previous(path)
						}
						t.Cleanup(func() { mcpReadDir = previous })
					} else {
						err = os.Chmod(config, 0000)
						t.Cleanup(func() { _ = os.Chmod(config, 0700) })
					}
				case "file config":
					if err = os.RemoveAll(config); err != nil {
						t.Fatal(err)
					}
					err = os.WriteFile(config, []byte("not a directory"), 0600)
				case "symlink root":
					root := filepath.Join(t.TempDir(), "home")
					requireGeminiSymlink(t, sh.Root, root)
					sh.Root = root
				}
				if err != nil {
					t.Fatal(err)
				}
				args := []string{"-p", "x", "--sandbox", "--agent", sh.AgentID}
				if mode == fenceWorkspaceWrite {
					args = append(args, "--mode", "accept-edits", "--add-dir", ws)
				}
				got := verifyFence(args, mode, sh, ws)
				if name == "shipped" {
					if !got.Verified || got.HardRefuse {
						t.Fatalf("positive control: %+v", got)
					}
				} else if got.Verified || !got.HardRefuse || !strings.Contains(got.Reason, "MCP registry closure") {
					t.Fatalf("closure must refuse before spawn: %+v", got)
				}
			})
		}
	}
}
