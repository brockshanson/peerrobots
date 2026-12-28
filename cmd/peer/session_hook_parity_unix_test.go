//go:build unix

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSessionHook_ByteIdenticalToTheRetiredScript(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("test binary: %v", err)
	}
	retired, err := filepath.Abs(filepath.Join("testdata", "session-hook", "session-reconcile-v0.sh"))
	if err != nil {
		t.Fatal(err)
	}
	shipped, err := filepath.Abs(filepath.Join("..", "..", "plugin", "payload", "scripts", "session-reconcile.sh"))
	if err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	shim := "#!/bin/sh\n" + detachHelperEnv + "=1 exec '" + bin + "' -test.run='^$' -- \"$@\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "peer"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, tc := range sessionHookCases() {
		t.Run(tc.name, func(t *testing.T) {
			registryRoot, logDir := tc.setup(t)
			env := append(os.Environ(),
				"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
				"PEER_REGISTRY_ROOT="+registryRoot,
				"PEERROBOTS_LOG_DIR="+logDir,
			)
			run := func(name string, argv ...string) []byte {
				var out, errOut bytes.Buffer
				cmd := exec.Command(argv[0], argv[1:]...)
				cmd.Env, cmd.Stdout, cmd.Stderr = env, &out, &errOut
				if err := cmd.Run(); err != nil {
					t.Fatalf("%s: %v (stderr %q)", name, err, errOut.String())
				}
				if errOut.Len() != 0 {
					t.Fatalf("%s wrote stderr: %q", name, errOut.String())
				}
				return out.Bytes()
			}
			fromRetired := run("session-reconcile-v0.sh", bash, retired)
			fromShipped := run("session-reconcile.sh", bash, shipped)
			fromBinary := run("peer status --session-hook", filepath.Join(binDir, "peer"), "status", "--session-hook")
			if !bytes.Equal(fromRetired, fromBinary) || !bytes.Equal(fromRetired, fromShipped) {
				t.Fatalf("output differs\nretired script: %q\nshipped script: %q\nbinary:         %q", fromRetired, fromShipped, fromBinary)
			}
		})
	}
}

func TestSessionHook_ShippedScriptFallsBackOnAnOlderRuntime(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("test binary: %v", err)
	}
	retired, _ := filepath.Abs(filepath.Join("testdata", "session-hook", "session-reconcile-v0.sh"))
	shipped, _ := filepath.Abs(filepath.Join("..", "..", "plugin", "payload", "scripts", "session-reconcile.sh"))
	binDir := t.TempDir()
	shim := "#!/bin/sh\n" +
		"for a in \"$@\"; do [ \"$a\" = --session-hook ] && { echo 'peer: status: unknown flag \"--session-hook\"' >&2; exit 2; }; done\n" +
		detachHelperEnv + "=1 exec '" + bin + "' -test.run='^$' -- \"$@\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "peer"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	registryRoot, logDir := sessionHookCases()[0].setup(t)
	env := append(os.Environ(),
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"PEER_REGISTRY_ROOT="+registryRoot,
		"PEERROBOTS_LOG_DIR="+logDir,
	)
	run := func(script string) []byte {
		cmd := exec.Command(bash, script)
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v", script, err)
		}
		return out
	}
	fromRetired, fromShipped := run(retired), run(shipped)
	if len(fromRetired) == 0 || !bytes.Equal(fromRetired, fromShipped) {
		t.Fatalf("older runtime: retired=%q shipped=%q, want the same non-empty line", fromRetired, fromShipped)
	}
}
