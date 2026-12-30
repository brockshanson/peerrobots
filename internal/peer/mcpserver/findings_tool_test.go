package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

func TestPeerAskPassesFindingsOnlyWhenAsked(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	var got []string
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		got = args
		return []byte(`{"engagement_id":"eng_durable"}`), nil, nil
	}
	for _, c := range []struct {
		raw  string
		want bool
	}{{`{"seat":"codex","request":"r","detach":true,"findings":true}`, true}, {`{"seat":"codex","request":"r","detach":true}`, false}} {
		if _, err := srv.callPeerAsk(context.Background(), json.RawMessage(c.raw), ""); err != nil {
			t.Fatal(err)
		}
		has := false
		for _, a := range got {
			has = has || a == "--findings"
		}
		if has != c.want {
			t.Fatalf("%s: argv %q", c.raw, got)
		}
	}
}

func TestPeerAskReviewMapsOnlyWhenAsked(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	var got []string
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		got = append([]string(nil), args...)
		return []byte(`{"engagement_id":"eng_durable"}`), nil, nil
	}
	for _, tc := range []struct {
		name, raw string
		want      []string
	}{
		{
			name: "off",
			raw:  `{"seat":"codex","request":"r","detach":true}`,
			want: []string{"ask", "codex", "--detach", "--json", "--", "r"},
		},
		{
			name: "on",
			raw:  `{"seat":"codex","request":"r","review":"HEAD~1","detach":true}`,
			want: []string{"ask", "codex", "--detach", "--json", "--review", "HEAD~1", "--", "r"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got = nil
			res, err := srv.callPeerAsk(context.Background(), json.RawMessage(tc.raw), "")
			if err != nil || res.IsError || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("result=%+v err=%v argv=%q, want %q", res, err, got, tc.want)
			}
		})
	}
}

func TestPeerAskReviewSchemaRefusesNonStringBeforeCLI(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func([]string) ([]byte, error) { return nil, nil })
	res, err := srv.callPeerAsk(context.Background(), json.RawMessage(`{"seat":"codex","request":"r","review":true,"detach":true}`), "")
	if err != nil || !res.IsError || len(*calls) != 0 || !strings.Contains(res.Content[0].Text, "invalid arguments") {
		t.Fatalf("result=%+v err=%v calls=%q, want schema refusal before CLI", res, err, *calls)
	}
}

func TestPeerAskReviewRefusesFlagShapedRangeBeforeCLI(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func([]string) ([]byte, error) { return nil, nil })
	res, err := srv.callPeerAsk(context.Background(), json.RawMessage(`{"seat":"codex","request":"r","review":"--detach","detach":true}`), "")
	if err != nil || !res.IsError || len(*calls) != 0 || !strings.Contains(res.Content[0].Text, "--review requires a range") {
		t.Fatalf("result=%+v err=%v calls=%q, want the CLI's range refusal before argv", res, err, *calls)
	}
}

func TestPeerAskReviewRefusesEmptyRangeBeforeCLI(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func([]string) ([]byte, error) { return nil, nil })
	res, err := srv.callPeerAsk(context.Background(), json.RawMessage(`{"seat":"codex","request":"r","review":"","detach":true}`), "")
	if err != nil || !res.IsError || len(*calls) != 0 || !strings.Contains(res.Content[0].Text, "--review requires a range") {
		t.Fatalf("result=%+v err=%v calls=%q, want the CLI's empty-range refusal before argv", res, err, *calls)
	}
}

func TestPeerAskReviewRequiresAnAllowedRepositoryRoot(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	repo := canon(t, t.TempDir())
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	child := mkdirs(t, repo, "child")[0]

	newServer := func(allow []string) (*Server, *int) {
		t.Helper()
		srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		srv.cfg.AllowWorkdirs = allow
		srv.allow = srv.canonicalAllowlist()
		calls := 0
		srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
			calls++
			return []byte(`{"engagement_id":"eng_durable"}`), nil, nil
		}
		return srv, &calls
	}

	t.Run("allowlisted repository root permits review", func(t *testing.T) {
		srv, calls := newServer([]string{repo})
		res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"r","review":"HEAD~1","detach":true,"workdir":`+quote(repo)+`}`)
		if res.IsError || *calls != 1 {
			t.Fatalf("result=%+v calls=%d, want review passed to CLI", res, *calls)
		}
	})

	t.Run("allowlisted child of repository refuses review", func(t *testing.T) {
		srv, calls := newServer([]string{child})
		res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"r","review":"HEAD~1","detach":true}`)
		if !res.IsError || *calls != 0 || !strings.Contains(res.Content[0].Text, "review refused") || !strings.Contains(res.Content[0].Text, "Git repository root") || !strings.Contains(res.Content[0].Text, "inside an allowed workdir") {
			t.Fatalf("result=%+v calls=%d, want an allowed-repository-root refusal before CLI", res, *calls)
		}
	})

	t.Run("no allowlist keeps existing server-folder behavior", func(t *testing.T) {
		srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		called := false
		var gotDir string
		srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
			called, gotDir = true, CLIDir(ctx)
			if !reflect.DeepEqual(args, []string{"ask", "codex", "--detach", "--json", "--review", "HEAD~1", "--", "r"}) {
				t.Fatalf("argv=%q", args)
			}
			return []byte(`{"engagement_id":"eng_durable"}`), nil, nil
		}
		res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"r","review":"HEAD~1","detach":true}`)
		if res.IsError || !called || gotDir != "" {
			t.Fatalf("result=%+v called=%v cliDir=%q, want existing server-folder behavior", res, called, gotDir)
		}
	})
}

func TestPeerResultFindingsReturnsTheDocumentFaithfully(t *testing.T) {
	for _, c := range []struct {
		status string
		exit   error
		doc    string
	}{
		{"parsed", nil, `{"schema":"peer-findings.v1","schema_version":"1.0.0","engagement_id":"eng_one","turn":1,"status":"parsed","response":{"sha256":"` + strings.Repeat("0", 64) + `","bytes":1},"findings":[]}`},
		{"unparseable", cliExit(5), `{"schema":"peer-findings.v1","schema_version":"1.0.0","engagement_id":"eng_one","turn":1,"status":"unparseable","error":"no fenced json block in the answer","response":{"sha256":"` + strings.Repeat("0", 64) + `","bytes":1},"findings":null}`},
		{"no_answer", cliExit(5), `{"schema":"peer-findings.v1","schema_version":"1.0.0","engagement_id":"eng_one","turn":1,"status":"no_answer","error":"this turn captured no answer","response":null,"findings":null}`},
	} {
		srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
			if !reflect.DeepEqual(args, []string{"result", "--json", "eng_one", "--findings"}) {
				t.Fatalf("argv %q", args)
			}
			return []byte(c.doc), nil, c.exit
		}
		result := srv.callCLITool(context.Background(), "peer_result", json.RawMessage(`{"id":"eng_one","findings":true}`))
		sc, _ := json.Marshal(result.StructuredContent)
		var want, gotDoc map[string]interface{}
		json.Unmarshal([]byte(c.doc), &want)
		json.Unmarshal(sc, &gotDoc)
		if result.IsError || !reflect.DeepEqual(gotDoc, want) {
			t.Fatalf("%s: isError=%v structured=%s", c.status, result.IsError, sc)
		}
	}
}

func TestPeerResultFindingsSaysWhenTheHiresFilesWereNotSaved(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		return []byte(`{"schema":"peer-findings.v1","schema_version":"1.0.0","engagement_id":"eng_one","turn":1,"status":"parsed","response":{"sha256":"` + strings.Repeat("0", 64) + `","bytes":1},"findings":[]}`), nil, cliExit(emuExitProviderFailed)
	}
	result := srv.callCLITool(context.Background(), "peer_result", json.RawMessage(`{"id":"eng_one","findings":true}`))
	if !result.IsError || !strings.HasPrefix(result.Content[0].Text, "Hire failed. The files weren't saved.") || result.StructuredContent == nil {
		t.Fatalf("a failed hire's findings look successful: %+v", result)
	}
}

func TestAFailedHireWithoutAnAnswerSaysWhyItsFilesWereNotSaved(t *testing.T) {
	const why = "worktree capture: another Git command holds index.lock"
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		return []byte(`{"engagement_id":"eng_one","turn":1,"status":"error","error":{"code":"worktree_capture_failed","message":"` + why + `"}}`), nil, cliExit(emuExitProviderFailed)
	}
	for tool, args := range map[string]string{"peer_result": `{"id":"eng_one"}`, "peer_steer": `{"id":"eng_one","message":"go on"}`} {
		result := srv.callCLITool(context.Background(), tool, json.RawMessage(args))
		if !result.IsError || !strings.Contains(result.Content[0].Text, why) {
			t.Errorf("%s hides why the files were not saved: %+v", tool, result)
		}
	}
}

func TestPeerResultFindingsRefusesPaging(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	for _, raw := range []string{`{"id":"eng_one","findings":true,"max_bytes":10}`, `{"id":"eng_one","findings":true,"metadata_only":true}`} {
		if _, err := srv.cliArgv("peer_result", json.RawMessage(raw)); err == nil {
			t.Fatalf("%s accepted", raw)
		}
	}
}

func TestPeerResultFindingsNeverLaundersAnUnrelatedFailure(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		return []byte(`{"kind":"cli_error"}`), nil, cliExit(5)
	}
	if result := srv.callCLITool(context.Background(), "peer_result", json.RawMessage(`{"id":"eng_one","findings":true}`)); !result.IsError {
		t.Fatalf("a non-findings failure was returned as a result: %+v", result)
	}
}

func TestPeerAskNeverPassesUnfenced(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		t.Fatalf("an unfenced request reached the CLI: %q", args)
		return nil, nil, nil
	}
	result, err := srv.callPeerAsk(context.Background(), json.RawMessage(`{"seat":"gemini","request":"r","detach":true,"unfenced":true}`), "")
	if err != nil || result == nil || !result.IsError {
		t.Fatalf("peer_ask accepted unfenced: %+v %v", result, err)
	}
}

func TestPeerAskSurfacesAFenceUnenforcedRefusal(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "gemini"})
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		return []byte(`{"kind":"cli_error","error":{"code":"fence_unenforced","message":"fence_unenforced: refusing to start gemini with no enforced write boundary: installed agy 1.5.18 (measured: 1.3.0)"}}`), nil, cliExit(3)
	}
	result, err := srv.callPeerAsk(context.Background(), json.RawMessage(`{"seat":"gemini","request":"r","detach":true}`), "")
	if err != nil || result == nil || !result.IsError || !strings.Contains(fmt.Sprint(result.Content), "fence_unenforced") {
		t.Fatalf("refusal lost: %+v %v", result, err)
	}
}
