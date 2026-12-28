package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

const mcpCLIStdinChildEnv = "PEER_TEST_MCP_CLI_STDIN_CHILD"

func init() {
	if os.Getenv(mcpCLIStdinChildEnv) != "1" {
		return
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(2)
	}
	fmt.Printf("stdin-bytes=%d", len(data))
	os.Exit(0)
}

func TestMCPCLIChildGetsExplicitEmptyStdin(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(write, `{"jsonrpc":"2.0","method":"tools/call"}`); err != nil {
		t.Fatal(err)
	}
	if err := write.Close(); err != nil {
		t.Fatal(err)
	}
	previous := os.Stdin
	os.Stdin = read
	t.Cleanup(func() {
		os.Stdin = previous
		_ = read.Close()
	})
	t.Setenv(mcpCLIStdinChildEnv, "1")

	stdout, _, err := runMCPCLI(context.Background(), []string{"mcp-stdin-probe"})
	if err != nil || strings.TrimSpace(string(stdout)) != "stdin-bytes=0" {
		t.Fatalf("child stdin=%q err=%v, want an explicit empty reader", stdout, err)
	}
}

func TestMCPRecordedResultFixturesMatchRealResultCLI(t *testing.T) {
	root := t.TempDir()
	const id = "eng_mcp_refused_fixture"
	resultFixtureAtRoot(t, root, id, registry.StateError,
		fixtureTurn{turn: 1, status: envelope.StatusRefused, errMsg: "fixture provider refusal"})
	const digestFailedID = "eng_mcp_digest_failed_fixture"
	_, _, blobRoot := resultFixtureAtRoot(t, root, digestFailedID, registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "the original answer"})
	entries, err := os.ReadDir(filepath.Join(blobRoot, "sha256"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("digest-failed fixture blobs = %v, %v", entries, err)
	}
	if err := os.WriteFile(filepath.Join(blobRoot, "sha256", entries[0].Name()), []byte("a substituted answer"), 0o644); err != nil {
		t.Fatal(err)
	}

	binary := fakecli.Path(root, "peer")
	build := exec.Command("go", "build", "-tags", "standins", "-o", binary, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build actual peer CLI: %v\n%s", err, output)
	}

	for _, suffix := range [][]string{{"--metadata-only"}, {"--max-bytes", "1024"}} {
		args := append([]string{"result", "--json", id}, suffix...)
		cmd := exec.Command(binary, args...)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		stdout, err := cmd.Output()
		exitErr, ok := err.(*exec.ExitError)
		if !ok || exitErr.ExitCode() != exitRefused {
			t.Fatalf("peer %v exit=%v stderr=%s, want refusal exit %d", args, err, stderr.String(), exitRefused)
		}
		var object map[string]interface{}
		if err := json.Unmarshal(stdout, &object); err != nil {
			t.Fatalf("peer %v did not print JSON: %v\n%s", args, err, stdout)
		}
		if object["engagement_id"] != id || object["status"] != "refused" {
			t.Fatalf("peer %v object=%v, want recorded refusal facts", args, object)
		}
		errorObject, ok := object["error"].(map[string]interface{})
		if !ok || errorObject["message"] != "fixture provider refusal" {
			t.Fatalf("peer %v lost refusal detail: %v", args, object)
		}
	}

	args := []string{"result", "--json", digestFailedID, "--metadata-only"}
	cmd := exec.Command(binary, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err != nil {
		t.Fatalf("peer %v exit=%v stderr=%s, want success without opening the corrupt blob", args, err, stderr.String())
	}
	var object map[string]interface{}
	if err := json.Unmarshal(stdout, &object); err != nil {
		t.Fatalf("peer %v did not print JSON: %v\n%s", args, err, stdout)
	}
	if object["engagement_id"] != digestFailedID || object["status"] != "success" {
		t.Fatalf("peer %v object=%v, want recorded digest-failed success facts", args, object)
	}
}
