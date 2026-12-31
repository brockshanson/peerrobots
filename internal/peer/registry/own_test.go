package registry

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func isForeign(err error) bool {
	var foreign *ForeignRecordError
	return errors.As(err, &foreign)
}

func TestAJobSavedElsewhereIsShownButNeverActedOn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", os.Getenv("HOME"))
	theirs, mine := t.TempDir(), t.TempDir()
	row := minimalRow("eng_theirs", StateIdle, nil)
	if err := Create(theirs, row); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(theirs, "eng_theirs"); err != nil {
		t.Fatal("a job's own peer can't load it:", err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", os.Getenv("HOME"))
	if err := Create(mine, minimalRow("eng_mine", StateIdle, nil)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"eng_theirs.json", "eng_theirs.own"} {
		raw, err := os.ReadFile(filepath.Join(theirs, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mine, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	shown, err := LoadForReading(mine, "eng_theirs")
	if err != nil || !isForeign(shown.RefuseChange()) {
		t.Fatalf("reading: %v, %v", err, shown.RefuseChange())
	}
	_, loaded := Load(mine, "eng_theirs")
	_, updated := Update(mine, "eng_theirs", func(*Row) error { return errors.New("the change ran") })
	for what, err := range map[string]error{"Load": loaded, "Update": updated, "Save": Save(mine, minimalRow("eng_theirs", StateIdle, nil))} {
		if !isForeign(err) || !strings.Contains(err.Error(), TrustCommand) {
			t.Errorf("%s: %v", what, err)
		}
	}
	mark, _ := os.ReadFile(filepath.Join(mine, "eng_mine.own"))
	if err := os.WriteFile(filepath.Join(mine, "eng_theirs.own"), mark, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(mine, "eng_theirs"); !isForeign(err) {
		t.Fatal("another job's mark was accepted:", err)
	}
	if n, err := TrustAll(mine); n != 1 || err != nil {
		t.Fatalf("TrustAll = %d, %v", n, err)
	}
	if _, err := Load(mine, "eng_theirs"); err != nil {
		t.Fatal(err)
	}
}

func TestTheOwnMarkDoesntFollowXDGConfigHome(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := Create(root, minimalRow("eng_a", StateIdle, nil)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	if _, err := Load(root, "eng_a"); err != nil {
		t.Fatal("a job started from a desktop app can't be used in a terminal:", err)
	}
}

func TestAHomeThatCantBeWrittenStillWorks(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("file modes don't stop this user")
	}
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", t.TempDir())
	if err := os.Chmod(home, 0o500); err != nil {
		t.Fatal(err)
	}
	if err := Create(root, minimalRow("eng_a", StateIdle, nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root, "eng_a"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Create(t.TempDir(), minimalRow("eng_a", StateIdle, nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root, "eng_a"); !isForeign(err) {
		t.Fatal("the temporary key still counts beside the real one:", err)
	}
}

func TestADamagedKeyIsNamed(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	if err := Create(t.TempDir(), minimalRow("eng_a", StateIdle, nil)); err != nil {
		t.Fatal(err)
	}
	var key string
	_ = filepath.WalkDir(home, func(path string, d os.DirEntry, _ error) error {
		if d.Name() == "job-key" {
			key = path
		}
		return nil
	})
	if err := os.WriteFile(key, []byte("abcd\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ownKeys.Clear()
	if err := Create(t.TempDir(), minimalRow("eng_a", StateIdle, nil)); err == nil || !strings.Contains(err.Error(), key) {
		t.Fatal(err)
	}
}

func TestAChangedRecordIsNotTheUsersOwn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", os.Getenv("HOME"))
	root, folder := t.TempDir(), "/work/mine"
	row := minimalRow("eng_a", StateIdle, nil)
	row.Workdir, row.BaseCommit, row.ReadLimit, row.NetSites = &folder, "aaaa", "worktree", []string{}
	if err := Create(root, row); err != nil {
		t.Fatal(err)
	}
	path := rowPath(root, "eng_a")
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{{folder, "/work/theirs"}, {`"aaaa"`, `"bbbb"`}, {`"read_limit": "worktree"`, `"read_limit": "anything"`}} {
		changed := strings.Replace(string(saved), change[0], change[1], 1)
		if changed == string(saved) {
			t.Fatalf("the record has no %s", change[0])
		}
		if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(root, "eng_a"); !isForeign(err) {
			t.Errorf("a record with %s was accepted: %v", change[1], err)
		}
	}
	if err := os.WriteFile(path, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, next := range []*string{nil, &folder} {
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Update(root, "eng_a", func(r *Row) error { r.Workdir = next; return nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(root, "eng_a"); err != nil {
			t.Fatal("peer refuses its own change:", err)
		}
		after, _ := os.ReadFile(path)
		if err := os.WriteFile(path, before, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(root, "eng_a"); err != nil {
			t.Fatal("a peer killed before the record was replaced locks the job:", err)
		}
		if err := os.WriteFile(path, after, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAChangedLimitOrStarterIsNotTheUsersOwn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", os.Getenv("HOME"))
	root := t.TempDir()
	limits := func(read string) map[string]string {
		return map[string]string{"read": read, "write": "worktree", "web": "off", "net": "none", "services": "none", "ledger": "none", "secrets": "none"}
	}
	if err := Create(root, minimalRow("eng_a", StateIdle, nil)); err != nil {
		t.Fatal(err)
	}
	for name, set := range map[string]func(*Row){
		"grant": func(r *Row) { r.Grant = limits("build") },
		"widest": func(r *Row) {
			r.Widest = &Widest{Grant: limits("anything"), NotHeld: []string{}, HireReads: []string{"~/a"}}
		},
		"hire_reads":               func(r *Row) { r.HireReads = []string{"~/lib"} },
		"caller_engagement_id":     func(r *Row) { r.CallerEngagementID = "eng_0123456789abcdefghjkmnpqrs" },
		"post_run_fence_downgrade": func(r *Row) { r.PostRunFenceDowngrade = &envelope.FenceDowngrade{Reason: "hash_mismatch"} },
		"model_requested":          func(r *Row) { r.ModelRequested = "one" },
		"effort_requested":         func(r *Row) { r.EffortRequested = "high" },
		"brief":                    func(r *Row) { r.Brief.Path = "/work/brief" },
		"attachments":              func(r *Row) { r.Attachments = []envelope.Attachment{{Name: "a", SHA256: strings.Repeat("a", 64)}} },
		"source":                   func(r *Row) { r.Source = &Source{Dirty: true, DiffSHA256: strings.Repeat("a", 64)} },
		"gate_source":              func(r *Row) { who := "agent-judge"; r.GateSource = &who },
	} {
		if _, err := Update(root, "eng_a", func(r *Row) error { set(r); return nil }); err != nil {
			t.Fatal(name, err)
		}
		if _, err := Load(root, "eng_a"); err != nil {
			t.Fatalf("%s: peer refuses its own change: %v", name, err)
		}
		// Settles the mark on this record alone, because an update also keeps the one before.
		if _, err := Update(root, "eng_a", func(r *Row) error { r.WebSearch = !r.WebSearch; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	path := rowPath(root, "eng_a")
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"grant", "widest", "hire_reads", "caller_engagement_id", "post_run_fence_downgrade", "model_requested", "effort_requested", "brief", "attachments", "gate_source", "source", "created_at"} {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(saved, &fields); err != nil {
			t.Fatal(err)
		}
		if fields[field] == nil {
			t.Fatalf("the record has no %s", field)
		}
		delete(fields, field)
		changed, _ := json.Marshal(fields)
		if err := os.WriteFile(path, changed, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(root, "eng_a"); !isForeign(err) {
			t.Errorf("a record without its %s was accepted: %v", field, err)
		}
	}
	if err := os.WriteFile(path, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root, "eng_a"); err != nil {
		t.Fatal("the control failed:", err)
	}
}

const fullRecord = `{
 "engagement_schema_version": "3.14.0", "name": "n", "driver_tier": "process", "tenure": "resumable", "integration": "none", "state": "idle", "turns": 2,
 "verb": "hire", "seat": "codex", "created_at": "2026-12-29T00:00:00Z", "brief": {"sha256": "aa", "path": "/b", "bytes": 3}, "attachments": [{"name": "a", "size": 1, "sha256": "bb"}], "source": {"head": "ffffffffffffffffffffffffffffffffffffffff", "dirty": true, "diff_sha256": "ff"},
 "workdir": "/w", "project": {"dir": "/p", "git": "/p/.git"}, "base_commit": "cc", "base_branch": "refs/heads/main",
 "parent_engagement_id": "eng_p", "parent_kind": "ask", "voice_engagement_ids": ["eng_v"], "winner_engagement_id": "eng_w", "gate_source": "agent-judge",
 "ask_plan_grant": {"request_sha256": "dd", "grant_version": 2, "plan_id": "eng_p", "kind": "ask_plan", "admitted_at": "2026-12-29T00:00:00Z", "mode": "enforced", "limit": 24, "window_seconds": 3600, "count_before": 1, "count_after": 2, "count_unit": "u", "pool_scope": "s", "charged_units": 1, "slots": [{"id": "eng_v", "role": "ask_0"}]}, "ask_plan_role": "ask_0", "caller_engagement_id": "eng_c",
 "role": {"name": "r", "sha256": "ee", "text": "<t> & more", "defined_by": "caller"}, "model_requested": "m", "effort_requested": "high", "read_limit": "build", "secrets_limit": "none", "web_search": true, "net_sites": ["go.dev"],
 "grant": {"read": "build", "web": "off"}, "widest": {"grant": {"read": "anything"}, "not_held": ["web"], "hire_reads": ["~/a"]}, "hire_reads": ["~/b"],
 "fence": {"net": {"mode": "deny", "enforcement": "honor", "honor_reason": "unmeasured", "detail": "d", "sub_claims": [{"name": "local", "mode": "deny", "enforcement": "enforced", "enforced_by": "peer"}]}}, "fence_basis": "applied", "fence_request": {"net": {"mode": "deny"}},
 "post_run_fence_downgrade": {"reason": "company_policy"}, "continuation": {"kind": "conversation", "id": "x", "scope": "any_session"}, "bead_id": "b-1", "bead_actor": "me", "ledger": "shared-beads"
}`

func TestTheMarkIsStable(t *testing.T) {
	const want = "1:a141ff6b12dcd9602847210a0f7b4033a9dafbf0c3bfa5b80736667c9dc87e0b"
	var row Row
	if err := json.Unmarshal([]byte(fullRecord), &row); err != nil {
		t.Fatal(err)
	}
	voice := 0
	row.mcpAdmission = &MCPAdmission{Origin: "mcp_hire", RowRole: "voice", VoiceIndex: &voice, Grant: *row.AskPlanGrant, Execution: MCPExecution{RepositoryRoot: "/p", BaseRef: "main", BaseCommit: "cc", ArchiveRoot: "/a"}}
	key := []byte(strings.Repeat("k", 32))
	if got, err := ownMark(key, "1", "eng_a", &row); err != nil || got != want {
		t.Errorf("version 1 gives %s, %v. Jobs saved with it would look foreign; read the rule above ownFields", got, err)
	}
	if got, err := ownMark(key, "1", "eng_a", &Row{}); err != nil || got != "1:45667439c2b70d79b60858a8b2a6be09b3a88314529ec8c2fd1323f2b2d0da89" {
		t.Errorf("version 1 gives an empty record %s, %v", got, err)
	}
	if got, err := ownMark(key, "2", "eng_a", &row); err == nil {
		t.Errorf("an unknown version gives a mark: %s", got)
	}
	covered := ownFields["1"]("eng_a", &row)
	for name, value := range covered {
		if reflect.ValueOf(value).IsZero() {
			t.Errorf("the full record leaves out %s", name)
		}
	}
	open := strings.Fields("engagement_schema_version name driver_tier tenure integration state turns model_observed mint_pid mint_host last_turn_at timing retired_at retire_reason harvested_at voices gate_claimed_by gate_claimed_at redispatch_of delegation_id delegation_of")
	for _, field := range reflect.VisibleFields(reflect.TypeOf(row)) {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" || name == "-" || name == "engagement_id" {
			continue
		}
		if _, in := covered[name]; in == slices.Contains(open, name) {
			t.Errorf("%s: say in one place whether the mark covers it", name)
		}
	}
}

func TestTrustingLeavesANewerPeersJobAlone(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", os.Getenv("HOME"))
	root := t.TempDir()
	if err := Create(root, minimalRow("eng_a", StateIdle, nil)); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(rowPath(root, "eng_a"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rowPath(root, "eng_a"), rewriteRecord(t, saved, func(record, row map[string]any) {
		laterRecord(record, row)
		row["verb"] = "later"
	}), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(ownPath(root, "eng_a"))
	told := 0
	added, err := TrustAll(root, func(*Row) { told++ })
	after, _ := os.ReadFile(ownPath(root, "eng_a"))
	if err != nil || added != 0 || told != 1 || string(before) != string(after) || len(before) == 0 {
		t.Fatalf("added %d, told %d, %v; the mark was %q and is %q", added, told, err, before, after)
	}
}

var recordReaders = map[string]string{
	"cmd/peer/access_audit.go runAccessAudit":                          "shows; auditJob says unknown for another's job",
	"cmd/peer/ack_cmd.go runAck":                                       "checks",
	"cmd/peer/ask_human.go rowVerb":                                    "shows a hint",
	"cmd/peer/ask_human.go followUpRow":                                "shows a hint",
	"cmd/peer/ask_human.go writeAskFollowUpHint":                       "shows a hint",
	"cmd/peer/ask_json.go writeCompletedTurn":                          "shows the answer",
	"cmd/peer/ask_panel.go loadPanelVoice":                             "shows the answer",
	"cmd/peer/ask_panel.go loadPanelSynthesis":                         "shows the answer",
	"cmd/peer/ask_panel.go printAskChildren":                           "shows the panel; ReadAskPlanManifest checks before it opens the plan",
	"cmd/peer/ask_timeout.go finishTimedAskWithReviewSkipped":          "shows the answer",
	"cmd/peer/cli_errors.go loadCLIEngagementToChange":                 "checks",
	"cmd/peer/discovery_hints.go writeOldFailureFooter":                "counts old failures",
	"cmd/peer/events_cmd.go runEvents":                                 "shows events; the record only has to exist",
	"cmd/peer/hire_harvest_cmd.go runHireHarvest":                      "the record only has to exist",
	"cmd/peer/judge_cmd.go loadJudgeSubject":                           "checks",
	"cmd/peer/panel_hint.go panelVoicesHint":                           "shows a hint",
	"cmd/peer/receipt_cmd.go runReceipt":                               "shows the receipt",
	"cmd/peer/result_cmd.go runResult":                                 "shows the answer; ReadAskPlanManifest checks before it opens the plan, and --ack goes through Update",
	"internal/peer/askbudget/store.go loadRows":                        "counts starts",
	"internal/peer/engage/ask_plan.go settleAskPanel":                  "reads if a voice ended; the panel it closes comes from Load",
	"internal/peer/engage/hire_judge.go LoadParentHire":                "shows the hire this command ran",
	"internal/peer/engage/hire_land.go resolveLandFamily":              "checks",
	"internal/peer/engage/hire_land.go ClaimedHireLand":                "checks",
	"internal/peer/engage/hire_parent.go HarvestParentHireWithOptions": "shows the changes; harvestBase checks before it opens a recorded repository",
	"internal/peer/hireauth/runtime.go Recover":                        "checks",
	"internal/peer/ledger/ledger.go Bead":                              "adds up usage",
	"internal/peer/reaper/ask_plan.go SweepAskPlans":                   "checks",
	"internal/peer/reaper/ask_plan.go sweepOneAskPlan":                 "reads if a voice ended; every change goes through Update",
	"internal/peer/reaper/mcp_preserve.go newerFamily":                 "checks",
	"internal/peer/reaper/parent.go SweepParentedHires":                "newerFamily checks before anything changes",
	"internal/peer/reaper/stranded.go SweepStrandedInvocations":        "checks",
	"internal/peer/registry/own.go asLoaded":                           "reads back what peer is about to save",
	"internal/peer/registry/own.go claim":                              "checks",
	"internal/peer/registry/own.go TrustAll":                           "marks what the user says is theirs",
	"internal/peer/registry/registry.go Load":                          "checks",
	"internal/peer/registry/registry.go FindByDelegationID":            "finds an id",
	"internal/peer/registry/storage.go checkStoredReplacement":         "compares what must not change; claim checks before the write",
	"internal/peer/resultread/bounded.go ReadBodyLimited":              "shows the answer",
	"internal/peer/resultread/overview.go ReadOverview":                "shows the answers",
	"internal/peer/resultread/page.go secureLatest":                    "finds an id",
	"internal/peer/resultread/page.go ReadMetadata":                    "shows the answer",
	"internal/peer/resultread/page.go ValidateRegistry":                "the records only have to be readable",
	"internal/peer/resultread/page.go secureOptionalRow":               "shows the answer",
	"internal/peer/resultread/resultread.go LatestCapturedID":          "finds an id",
	"internal/peer/resultread/resultread.go Read":                      "shows the answer",
	"internal/peer/status/query.go readRow":                            "shows the status; ReadAskPlanManifest checks before it opens the plan, observeChangedPathsContext before it opens the job's folder",
}

func TestNewReadersOfAJobSayWhatTheyDoWithIt(t *testing.T) {
	loaders := strings.Fields("LoadForReading DecodeForReading DecodeStoredRowForReading DecodeStoredRow loadCLIEngagement ResolveHireFamily loadHireFamilyVoices SecureRow secureRow")
	repo := filepath.Join("..", "..", "..")
	found := map[string]bool{}
	for _, top := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(repo, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(repo, path)
			if err != nil {
				return err
			}
			for _, decl := range file.Decls {
				name, checks, reads, opens := "a variable", false, false, false
				if f, ok := decl.(*ast.FuncDecl); ok {
					name = f.Name.Name
					if slices.Contains(loaders, name) {
						continue
					}
				}
				ast.Inspect(decl, func(n ast.Node) bool {
					if id, ok := n.(*ast.Ident); ok {
						reads = reads || slices.Contains(loaders, id.Name)
						checks = checks || id.Name == "RefuseChange" || id.Name == "RefuseForeign"
					}
					if path, ok := n.(*ast.SelectorExpr); ok && path.Sel.Name == "Path" {
						brief, ok := path.X.(*ast.SelectorExpr)
						opens = opens || ok && brief.Sel.Name == "Brief"
					}
					if call, ok := n.(*ast.SelectorExpr); ok && call.Sel.Name == "Load" {
						from, ok := call.X.(*ast.Ident)
						checks = checks || ok && from.Name == "registry"
					}
					return true
				})
				key := filepath.ToSlash(rel) + " " + name
				if opens && !checks {
					t.Errorf("%s opens the file that a job's record names, without RefuseChange or RefuseForeign first", key)
				}
				if !reads {
					continue
				}
				found[key] = true
				why, listed := recordReaders[key]
				if !listed {
					t.Errorf("%s reads a job's record without a check that it's this user's. Use registry.Load, or RefuseChange before it acts; if it only shows the job, say so in recordReaders", key)
				}
				if strings.HasPrefix(why, "checks") && !checks {
					t.Errorf("%s no longer calls RefuseChange", key)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for key := range recordReaders {
		if !found[key] {
			t.Errorf("%s reads no record now; take it off the list", key)
		}
	}
}
