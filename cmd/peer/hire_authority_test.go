package main

import (
	"context"
	"crypto/sha256"
	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/testutil/beadtest"
	"reflect"

	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Only the test executable's existing TestMain reexec path calls this seam. No production env bypass.
func installH3CLIProviderAndAuthorityFixtures() {
	if os.Getenv("PEER_TEST_H3_CLI") == "" {
		return
	}
	prepareRecoveredHireOptions = func(ctx context.Context, row *registry.Row, opts engage.HireOptions) (engage.HireOptions, error) {
		if a, ok := registry.MCPAdmissionOf(row); ok {
			cfg := hireauth.Config{RepositoryRoot: a.Execution.RepositoryRoot, RegistryRoot: opts.RegistryRoot, WorktreeRoot: worktreeRootFromEnv(os.Getenv), ArchiveRoot: a.Execution.ArchiveRoot, BlobRoot: opts.BlobRoot, EnvelopeRoot: opts.EnvelopeRoot, LogDir: opts.LogDir, Dependencies: &hireauth.Dependencies{CleanRelease: func() bool { return os.Getenv("PEER_TEST_H3_CLI") == "valid" }, LookPath: func(string) (string, error) { return os.Getenv("PEER_TEST_H3_BD"), nil }}}
			opts.MCPConfig = &cfg
		}
		return engage.PrepareRecoveredHireOptions(ctx, row, opts)
	}
	base := resolveHireLauncher
	resolveHireLauncher = func(seat, model, effort string, getenv func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
		f, e := os.OpenFile(os.Getenv("PEER_TEST_H3_RESOLUTION"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if e != nil {
			return nil, "", "", e
		}
		_, e = f.WriteString("resolve\n")
		f.Close()
		if e != nil {
			return nil, "", "", e
		}
		return base(seat, model, effort, getenv, stderr)
	}
}

type h3CLIFixture struct {
	opts                                                   engage.HireOptions
	mint                                                   *engage.HireMintResult
	bin, bd, tools, release, resolution, judgeArgs, ledger string
}

func newH3CLI(t *testing.T, n int) *h3CLIFixture {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	repo, _ := filepath.EvalSymlinks(gitTestRepoForHireE2E(t))
	beadtest.Trust(t, bead.SetTrust, repo)
	tools := filepath.Join(root, "tools")
	os.Mkdir(tools, 0700)
	ledger := filepath.Join(root, "ledger.txt")
	bd := fakecli.Install(t, tools, "bd", fakecli.Config{Stdout: `{"id":"fixture-obligation"}`, Record: &fakecli.Record{Path: ledger, Append: true, Args: "space"}})
	args := filepath.Join(root, "judge-argv.txt")
	reply := `{"result":"{\"winner_index\":0,\"reasoning\":\"fixture judgment\"}"}`
	fakecli.Install(t, tools, "claude", fakecli.Config{Stdout: reply, DrainStdin: true, Record: &fakecli.Record{Path: args, Args: "lines"}})
	opts := engage.HireOptions{Brief: "fixture hire", Seat: "codex", ModelRequested: "fixture-model", Voices: n, RepoRoot: repo, BaseRef: "HEAD", RegistryRoot: filepath.Join(root, "registry"), WorktreeRoot: filepath.Join(root, "worktrees"), ArchiveRoot: filepath.Join(root, "archive"), BlobRoot: filepath.Join(root, "blobs"), EnvelopeRoot: filepath.Join(root, "envelopes"), LogDir: filepath.Join(root, "events"), SessionID: "fixture-session", RunID: "fixture-run", BeadActor: "fixture/peer-hire"}
	q := askbudget.PlanRequest{Kind: askbudget.KindHire}
	for i := 0; i < n; i++ {
		id, e := idgen.NewEngagementID()
		if e != nil {
			t.Fatal(e)
		}
		q.Slots = append(q.Slots, askbudget.Slot{ID: id, Role: fmt.Sprintf("voice_%d", i)})
	}
	if n == 1 {
		q.ID = q.Slots[0].ID
	} else {
		q.ID, _ = idgen.NewEngagementID()
		id, _ := idgen.NewEngagementID()
		q.Slots = append(q.Slots, askbudget.Slot{ID: id, Role: "judge"})
	}
	req := engage.PlannedHireRequest{Plan: q, Service: askbudget.Service{}, Policy: askbudget.Policy{Limit: 24, WindowSeconds: 3600}, PrepareRuntime: func(ctx context.Context, c engage.PlannedHireContext) (*hireauth.Runtime, error) {
		return hireauth.Prepare(ctx, hireauth.Config{RepositoryRoot: c.Execution.RepositoryRoot, RegistryRoot: c.RegistryRoot, WorktreeRoot: c.WorktreeRoot, ArchiveRoot: c.Execution.ArchiveRoot, BlobRoot: c.BlobRoot, EnvelopeRoot: c.EnvelopeRoot, LogDir: c.LogDir, Dependencies: &hireauth.Dependencies{CleanRelease: func() bool { return true }, LookPath: func(string) (string, error) { return bd, nil }}}, c.Execution)
	}}
	r, e := engage.MintPlannedHire(context.Background(), opts, &hireDetachTestLauncher{seat: "codex"}, req)
	if e != nil {
		t.Fatal(e)
	}
	bin, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	release := filepath.Join(root, "release")
	os.Mkdir(release, 0700)
	return &h3CLIFixture{opts: opts, mint: r, bin: bin, bd: bd, tools: tools, release: release, resolution: filepath.Join(root, "resolution.txt"), judgeArgs: args, ledger: ledger}
}
func (h *h3CLIFixture) run(t *testing.T, mode, cwd string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.bin, append([]string{"--"}, args...)...)
	cmd.Dir = cwd
	cmd.Env = workerStateEnv(os.Environ(), h.opts.RegistryRoot, h.opts.BlobRoot, h.opts.EnvelopeRoot, h.opts.LogDir)
	cmd.Env = append(cmd.Env, detachHelperEnv+"=1", "PEERROBOTS_DIR="+filepath.Dir(h.opts.RegistryRoot), "PEER_TEST_H3_CLI="+mode, "PEER_TEST_H3_BD="+h.bd, "PEER_TEST_H3_RESOLUTION="+h.resolution, "PEER_WORKTREE_ROOT="+h.opts.WorktreeRoot, "PEER_ARCHIVE_ROOT="+h.opts.ArchiveRoot, "PEER_TEST_HIRE_RELEASE_DIR="+h.release, "PATH="+h.tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, e := cmd.CombinedOutput()
	return string(out), e
}
func TestH3CLIRoutingWorkerUsesRuntimeBeforeResolution(t *testing.T) {
	h := newH3CLI(t, 1)
	id := h.mint.EngagementID
	os.WriteFile(filepath.Join(h.release, id+".release"), nil, 0600)
	before, _ := os.ReadFile(h.ledger)
	beforeEvents := h3TreeDigest(t, h.opts.LogDir)
	out, e := h.run(t, "invalid", t.TempDir(), "__hire-worker", id)
	if e == nil || !strings.Contains(out, "hire_release_unavailable") {
		t.Fatal("MCP no-bead bypassed capability", out, e)
	}
	if _, e = os.Stat(h.resolution); !os.IsNotExist(e) {
		t.Fatal("seat resolved before authority")
	}
	row, _ := registry.Load(h.opts.RegistryRoot, id)
	after, _ := os.ReadFile(h.ledger)
	if reflect.DeepEqual(beforeEvents, h3TreeDigest(t, h.opts.LogDir)) {
		t.Fatal("authority failure left no terminal event")
	}
	if row.State != registry.StateError || string(after) != string(before) {
		t.Fatal("invalid worker did not terminalize without touching the ledger")
	}
	stub, err := envelope.ReadTurn(h.opts.EnvelopeRoot, id, 0)
	if err != nil || stub.Status != envelope.StatusError || stub.Error == nil {
		t.Fatalf("authority failure stub = %+v, %v; want a terminal error envelope", stub, err)
	}

	valid := newH3CLI(t, 1)
	id = valid.mint.EngagementID
	os.WriteFile(filepath.Join(valid.release, id+".release"), nil, 0600)
	out, e = valid.run(t, "valid", t.TempDir(), "__hire-worker", id)
	if e != nil {
		t.Fatal("valid wrong-cwd worker", out, e)
	}
	row, e = registry.Load(valid.opts.RegistryRoot, id)
	if e != nil || row.State != registry.StateIdle {
		t.Fatal("worker result", row, e)
	}
	page, e := (resultread.Reader{RegistryRoot: valid.opts.RegistryRoot, EnvelopeRoot: valid.opts.EnvelopeRoot, BlobRoot: valid.opts.BlobRoot}).ReadPage(resultread.PageQuery{Selection: resultread.Selection{ID: id, Turn: 1}, MaxBytes: 65536})
	if e != nil || !page.DigestVerified || page.Text != "hire voice response "+id {
		t.Fatal("worker canonical body", page, e)
	}
	if _, e = os.Stat(valid.resolution); e != nil {
		t.Fatal("positive resolution missing", e)
	}
	t.Log("actual CLI __hire-worker route via declared test executable/authority/seat seams; no provider/native release claim")
}
func (h *h3CLIFixture) terminal(t *testing.T) {
	t.Helper()
	for _, v := range h.mint.Voices {
		r, e := registry.Load(h.opts.RegistryRoot, v.EngagementID)
		if e != nil {
			t.Fatal(e)
		}
		ref, e := blob.Write(h.opts.BlobRoot, []byte("fixture answer"))
		if e != nil {
			t.Fatal(e)
		}
		now := time.Now().UTC().Format(time.RFC3339)
		env := &envelope.Envelope{EnvelopeVersion: envelope.Version, EngagementID: r.EngagementID, Turn: 1, Seat: r.Seat, DriverTier: r.DriverTier, Status: envelope.StatusSuccess, Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel(r.ModelRequested), Usage: envelope.UnreportedUsage(), Response: &envelope.Response{BlobPath: ref.Path, SHA256: ref.SHA256, Bytes: ref.Bytes, Store: blob.StoreName}, Fence: r.Fence, FenceBasis: r.FenceBasis, StartedAt: now, EndedAt: now}
		if _, _, e = envelope.Store(h.opts.EnvelopeRoot, env); e != nil {
			t.Fatal(e)
		}
		if _, e = registry.Update(h.opts.RegistryRoot, r.EngagementID, func(r *registry.Row) error { r.State = registry.StateIdle; r.Turns = 1; return nil }); e != nil {
			t.Fatal(e)
		}
	}
}
func TestH3CLIFinishKillAndRedispatchAuthority(t *testing.T) {
	for _, verb := range []string{"finish", "kill", "redispatch"} {
		t.Run(verb, func(t *testing.T) {
			h := newH3CLI(t, 2)
			h.terminal(t)
			id := h.mint.EngagementID
			before, _ := os.ReadFile(filepath.Join(h.opts.RegistryRoot, id+".json"))
			ledger, _ := os.ReadFile(h.ledger)
			beforeEvents := h3TreeDigest(t, h.opts.LogDir)
			out, e := h.run(t, "invalid", t.TempDir(), "hire", verb, id)
			if e == nil {
				t.Fatal("invalid CLI authority accepted", out)
			}
			after, _ := os.ReadFile(filepath.Join(h.opts.RegistryRoot, id+".json"))
			ledgerAfter, _ := os.ReadFile(h.ledger)
			if !reflect.DeepEqual(beforeEvents, h3TreeDigest(t, h.opts.LogDir)) {
				t.Fatal("events changed before CLI authority")
			}
			if string(before) != string(after) || string(ledger) != string(ledgerAfter) {
				t.Fatal("CLI invalid authority effects", out)
			}
			if _, e = os.Stat(h.judgeArgs); !os.IsNotExist(e) {
				t.Fatal("judge before authority")
			}
			if verb == "redispatch" {
				if !strings.Contains(out, "hire_redispatch_refused") {
					t.Fatal(out)
				}
				if _, e = os.Stat(h.resolution); !os.IsNotExist(e) {
					t.Fatal("redispatch resolved seat")
				}
				return
			}
			out, e = h.run(t, "valid", t.TempDir(), "hire", verb, id)
			if e != nil {
				t.Fatal("functional CLI", verb, out, e)
			}
			p, e := registry.Load(h.opts.RegistryRoot, id)
			if e != nil || p.State != registry.StateIdle || p.GateClaimedBy == nil {
				t.Fatal("CLI election state", p, e)
			}
			raw, e := os.ReadFile(h.judgeArgs)
			if e != nil {
				t.Fatal("judge positive absent", out, e)
			}
			for _, flag := range []string{"--tools=", "--disallowedTools=mcp__*", "--strict-mcp-config", "--mcp-config", "{\"mcpServers\":{}}", "--restricted"} {
				if !strings.Contains(string(raw), flag+"\n") {
					t.Fatal("missing judge restriction", flag, string(raw))
				}
			}
		})
	}
}

func h3TreeDigest(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if _, e := os.Stat(root); os.IsNotExist(e) {
		return out
	}
	e := filepath.WalkDir(root, func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if !d.IsDir() {
			b, e := os.ReadFile(p)
			if e != nil {
				return e
			}
			rel, _ := filepath.Rel(root, p)
			out[rel] = fmt.Sprintf("%x", sha256.Sum256(b))
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
	return out
}
func TestH3CLIKillMintingCustodyWithoutProviderOrJudge(t *testing.T) {
	h := newH3CLI(t, 2)
	out, e := h.run(t, "valid", t.TempDir(), "hire", "kill", h.mint.EngagementID)
	if e != nil {
		t.Fatal(out, e)
	}
	p, e := registry.Load(h.opts.RegistryRoot, h.mint.EngagementID)
	if e != nil || p.State != registry.StateError {
		t.Fatal(p, e)
	}
	for _, v := range h.mint.Voices {
		row, e := registry.Load(h.opts.RegistryRoot, v.EngagementID)
		if e != nil || row.State != registry.StateError || row.Turns != 0 {
			t.Fatal("kill voice custody", row, e)
		}
	}
	grant, e := (askbudget.Service{}).LookupPlan(context.Background(), h.opts.RegistryRoot, p.EngagementID)
	if e != nil || grant == nil || grant.Grant.ChargedUnits != 3 {
		t.Fatal("kill refunded charge", grant, e)
	}
	for _, path := range []string{h.resolution, h.judgeArgs} {
		if _, e = os.Stat(path); !os.IsNotExist(e) {
			t.Fatal("minting kill invoked provider or judge", path)
		}
	}
}
