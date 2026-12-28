package mcpserver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAskAttachCopiesProjectFilesIntoScratch(t *testing.T) {
	srv, dirs := newWorkdirServer(t, succeedingLauncher(t))
	beta := dirs[1]
	writeFile(t, filepath.Join(beta, "greet.py"), "def greet(name): pass\n")
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"review it","attach":["greet.py"],"workdir":`+quote(beta)+`}`)
	if res.IsError {
		t.Fatalf("ask with an attachment failed: %+v", res)
	}
	matches, _ := filepath.Glob(filepath.Join(beta, ".peerrobots", "scratch", "*", "attached", "01-greet.py"))
	if len(matches) != 1 {
		t.Fatalf("attachment not copied into the engagement's scratch: %v", matches)
	}
	if got, _ := os.ReadFile(matches[0]); string(got) != "def greet(name): pass\n" {
		t.Fatalf("attachment content changed: %q", got)
	}
}

func TestAskAttachIsRefusedOutsideTheAllowedFolderBeforeAdmission(t *testing.T) {
	srv, dirs := newWorkdirServer(t, succeedingLauncher(t))
	alpha, beta := dirs[0], dirs[1]
	writeFile(t, filepath.Join(alpha, "secret.txt"), "not for beta")
	for _, attach := range []string{
		quote(filepath.Join(alpha, "secret.txt")),
		quote("../alpha/secret.txt"),
		quote("missing.txt"),
	} {
		res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"x","attach":[`+attach+`],"workdir":`+quote(beta)+`}`)
		if !res.IsError || !strings.Contains(res.Content[0].Text, "attachment refused") {
			t.Fatalf("attach %s was not refused: %+v", attach, res)
		}
		if attach == quote("missing.txt") && (!strings.Contains(res.Content[0].Text, `attachment 1 ("missing.txt") not found in the project folder`) || strings.Contains(res.Content[0].Text, "lstat")) {
			t.Fatalf("missing attachment error = %q, want its index and path in project-folder wording without raw lstat", res.Content[0].Text)
		}
	}
	if registryRows(t, alpha)+registryRows(t, beta) != 0 {
		t.Fatal("a refused attachment still minted an engagement")
	}
}

func TestAskAttachNamesSecondMissingPathRelativeToProjectFolder(t *testing.T) {
	srv, dirs := newWorkdirServer(t, succeedingLauncher(t))
	project := dirs[1]
	first := "mcp-attachment-" + filepath.Base(t.TempDir()) + ".txt"
	second := "mcp-attachment-" + filepath.Base(t.TempDir()) + ".txt"
	writeFile(t, filepath.Join(project, first), "present in the project folder")

	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"x","attach":[`+quote(first)+`,`+quote(second)+`],"workdir":`+quote(project)+`}`)
	if !res.IsError || !strings.Contains(res.Content[0].Text, `attachment 2 ("`+second+`") not found in the project folder`) {
		t.Fatalf("second missing attachment was not identified relative to its project: %+v", res)
	}
	if registryRows(t, project) != 0 {
		t.Fatal("a refused attachment still minted an engagement")
	}
}

func TestDetachedAskPassesAttachToTheCLI(t *testing.T) {
	srv, dirs := newWorkdirServer(t, succeedingLauncher(t))
	writeFile(t, filepath.Join(dirs[0], "a.txt"), "a")
	var got []string
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		got = args
		return []byte(`{"engagement_id":"eng_x"}`), nil, nil
	}
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"-x","detach":true,"attach":["a.txt"],"workdir":`+quote(dirs[0])+`}`)
	if res.IsError {
		t.Fatalf("detached attach failed: %+v", res)
	}
	if strings.Join(got, " ") != "ask codex --detach --json --attach a.txt -- -x" {
		t.Fatalf("CLI argv = %q", got)
	}
}

func TestAskAttachStaysInsideTheAllowedFolderNotItsRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	srv, _, _ := newTestServer(t, succeedingLauncher(t))
	repo := canon(t, t.TempDir())
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	sub := mkdirs(t, repo, "sub")[0]
	writeFile(t, filepath.Join(repo, "top.txt"), "repo-level secret")
	srv.cfg.AllowWorkdirs = []string{sub}
	emulatedState(t, srv).depsFor = func(string) AskDeps { return emulatedState(t, srv).deps }
	srv.allow = srv.canonicalAllowlist()
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"x","attach":["../top.txt"]}`)
	if !res.IsError || !strings.Contains(res.Content[0].Text, "is outside "+sub) {
		t.Fatalf("attachment escaped the allowed folder into its repo: %+v", res)
	}
}

func TestAskAttachOutsideWorkspaceUsesMCPRefusalSentenceInAllowListMode(t *testing.T) {
	srv, dirs := newWorkdirServer(t, succeedingLauncher(t))
	alpha, beta := dirs[0], dirs[1]
	outside := filepath.Join(alpha, "secret.txt")
	writeFile(t, outside, "not for beta")
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"x","attach":[`+quote(outside)+`],"workdir":`+quote(beta)+`}`)
	resolvedBeta, err := filepath.EvalSymlinks(beta)
	if err != nil {
		t.Fatal(err)
	}
	want := "attachment 1 (" + outside + ") is outside " + resolvedBeta + ": pass a workdir that contains the file (mcp-serve --allow-workdir sets which folders are allowed), or copy it in."
	if !res.IsError || !strings.Contains(res.Content[0].Text, want) {
		t.Fatalf("MCP refusal = %+v\nwant sentence %q", res, want)
	}
}

func TestFreezeAttachmentsUsesMCPRefusalSentenceWithoutAllowList(t *testing.T) {
	srv, _, _ := newTestServer(t, succeedingLauncher(t))
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("git", "init", "-q", workspace).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, output)
	}
	outside := filepath.Join(base, "secret.txt")
	writeFile(t, outside, "not for this engagement")
	_, err := srv.freezeAttachments([]string{outside}, workspace)
	if err == nil {
		t.Fatal("outside attachment was accepted without an allow list")
	}
	resolvedWorkspace, evalErr := filepath.EvalSymlinks(workspace)
	if evalErr != nil {
		t.Fatal(evalErr)
	}
	want := "attachment 1 (" + outside + ") is outside " + resolvedWorkspace + ": pass a workdir that contains the file (mcp-serve --allow-workdir sets which folders are allowed), or copy it in."
	if err.Error() != want {
		t.Fatalf("MCP refusal = %q\nwant %q", err, want)
	}
}

func TestAskAttachOutsideWorkspaceKeepsMCPPathSpelling(t *testing.T) {
	srv, dirs := newWorkdirServer(t, succeedingLauncher(t))
	workspace := dirs[1]
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"x","attach":["~/"],"workdir":`+quote(workspace)+`}`)
	resolvedWorkspace, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		t.Fatal(err)
	}
	want := "attachment 1 (~/) is outside " + resolvedWorkspace + ": pass a workdir that contains the file (mcp-serve --allow-workdir sets which folders are allowed), or copy it in."
	if !res.IsError || !strings.Contains(res.Content[0].Text, want) {
		t.Fatalf("MCP refusal = %+v\nwant sentence %q", res, want)
	}
}
