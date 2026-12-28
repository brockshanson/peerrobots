package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"

	"github.com/peerrobots/peerrobots/internal/peer/mcpserver"
)

func runMCPCLI(ctx context.Context, args []string) ([]byte, []byte, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	// The parent stdin carries MCP JSON-RPC. os/exec sends nil Stdin to the
	// null device already; assigning an explicit empty reader keeps that
	// boundary intact if this command is later changed to inherit os.Stdin.
	cmd.Stdin = bytes.NewReader(nil)
	// A call that chose a project folder runs the verb there, so its state
	// root is that folder's, exactly as if the user had cd'd into it.
	cmd.Dir = mcpserver.CLIDir(ctx)
	var out, diag bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diag
	err = cmd.Run()
	return out.Bytes(), diag.Bytes(), err
}
