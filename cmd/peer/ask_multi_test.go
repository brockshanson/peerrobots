package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type multiTestLauncher struct {
	fenceHook func()
	askJSONTestLauncher
	seat    driver.SeatID
	started chan string
	release chan struct{}
}

func (l *multiTestLauncher) Seat() driver.SeatID { return l.seat }
func (l *multiTestLauncher) Fence(r fence.Request) (fence.Profile, error) {
	if l.fenceHook != nil {
		l.fenceHook()
	}
	return l.askJSONTestLauncher.Fence(r)
}
func (l *multiTestLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	if l.started != nil {
		l.started <- string(l.seat)
		<-l.release
	}
	return l.askJSONTestLauncher.Invoke(ctx, e, brief)
}

func TestAskMultiConcurrentOrderedAndReplay(t *testing.T) {
	_, out, errout, root := briefHarness(t, false, "")
	t.Setenv("PEER_ASK_LIMIT", "2")

	started := make(chan string, 2)
	release := make(chan struct{})
	var closeRelease sync.Once
	var mu sync.Mutex
	var arrived []string

	go func() {
		for {
			seat := <-started
			mu.Lock()
			arrived = append(arrived, seat)
			n := len(arrived)
			mu.Unlock()
			if n >= 2 {
				closeRelease.Do(func() { close(release) })
				return
			}
		}
	}()

	var deadlocked atomic.Bool
	watchdog := time.AfterFunc(20*time.Second, func() {
		deadlocked.Store(true)
		closeRelease.Do(func() { close(release) })
	})
	defer watchdog.Stop()

	original := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = original })
	resolveAskLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return &multiTestLauncher{seat: driver.SeatID(seat), started: started, release: release}, model, effort, nil
	}
	code := run([]string{"ask", "gemini,codex", "question", "--json"}, out, errout)
	if deadlocked.Load() {
		mu.Lock()
		got := append([]string(nil), arrived...)
		mu.Unlock()
		t.Fatalf("concurrency barrier watchdog fired after 20s; only %v reached it (both children never started together)", got)
	}
	if code != 0 {
		t.Fatalf("multi exit %d stderr %s", code, readTestFile(t, errout))
	}
	var children []askPanelVoice
	if err := decodeAskPanelInto([]byte(readTestFile(t, out)), &children); err != nil {
		t.Fatal(err)
	}
	if len(children) != 2 || children[0].Seat != "gemini" || children[1].Seat != "codex" || voiceAnswer(children[0]) == nil || voiceAnswer(children[1]) == nil || !voiceDigestVerified(children[0]) {
		t.Fatalf("ordered outcomes: %+v raw=%s stderr=%s", children, readTestFile(t, out), readTestFile(t, errout))
	}
	rows, err := listMultiRows(filepath.Join(root, "registry"))
	if err != nil {
		t.Fatal(err)
	}
	var parent *registry.Row
	for i := range rows {
		if rows[i].ParentKind == "ask" {
			parent = &rows[i]
		}
	}
	if parent == nil || parent.State != registry.StateIdle || parent.WinnerEngagementID != nil {
		t.Fatalf("ask parent lifecycle %+v", parent)
	}
	replayOut, replayErr := newTestOutput(t), newTestOutput(t)
	if c := run([]string{"result", parent.EngagementID, "--json"}, replayOut, replayErr); c != 0 {
		t.Fatalf("result replay %d %s", c, readTestFile(t, replayErr))
	}
	if readTestFile(t, replayOut) != readTestFile(t, out) {
		t.Fatal("replayed child results changed")
	}
}

func TestAskMultiResultByMemberIDReturnsItsOwnAnswerNotThePanel(t *testing.T) {
	_, out, errout, root := briefHarness(t, false, "")
	original := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = original })
	resolveAskLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return &multiTestLauncher{seat: driver.SeatID(seat)}, model, effort, nil
	}
	if code := run([]string{"ask", "gemini,codex", "question", "--json"}, out, errout); code != 0 {
		t.Fatalf("multi exit %d stderr %s", code, readTestFile(t, errout))
	}
	rows, err := listMultiRows(filepath.Join(root, "registry"))
	if err != nil {
		t.Fatal(err)
	}
	var memberID string
	for i := range rows {
		if rows[i].ParentEngagementID != nil {
			memberID = rows[i].EngagementID
			break
		}
	}
	if memberID == "" {
		t.Fatal("no member row found")
	}
	memberOut, memberErr := newTestOutput(t), newTestOutput(t)
	if code := run([]string{"result", memberID, "--json"}, memberOut, memberErr); code != 0 {
		t.Fatalf("result <member-id> exit=%d stderr=%s", code, readTestFile(t, memberErr))
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal([]byte(readTestFile(t, memberOut)), &decoded); err != nil {
		t.Fatalf("result <member-id> JSON: %v; raw=%s", err, readTestFile(t, memberOut))
	}
	if decoded["parent_engagement_id"] != nil {
		t.Fatalf("result <member-id> must never return panel-shaped JSON: %s", readTestFile(t, memberOut))
	}
	if decoded["engagement_id"] != memberID {
		t.Fatalf("result <member-id> must return the member's OWN answer, got engagement_id=%v: %s", decoded["engagement_id"], readTestFile(t, memberOut))
	}
}

func TestAskMultiRefusesWholeBudgetBeforeProviders(t *testing.T) {
	_, out, errout, root := briefHarness(t, false, "")
	t.Setenv("PEER_ASK_LIMIT", "1")
	calls := 0
	original := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = original })
	resolveAskLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		l := &multiTestLauncher{seat: driver.SeatID(seat)}
		return &countMultiLauncher{multiTestLauncher: *l, calls: &calls}, model, effort, nil
	}
	code := run([]string{"ask", "--seats=codex,gemini", "question", "--json"}, out, errout)
	if code != exitRefused || calls != 0 {
		t.Fatalf("overbudget invoked %d code %d", calls, code)
	}
	rows, _ := listMultiRows(filepath.Join(root, "registry"))
	if len(rows) != 0 {
		t.Fatalf("overbudget made rows: %d", len(rows))
	}
	var refusal map[string]interface{}
	if json.Unmarshal([]byte(readTestFile(t, out)), &refusal) != nil {
		t.Fatalf("proven refusal did not retain its original object: %s", readTestFile(t, out))
	}
	refusalError, ok := refusal["error"].(map[string]interface{})
	if !ok || refusalError["code"] != "budget_exceeded" || refusal["parent_engagement_id"] != nil {
		t.Fatalf("proven refusal fabricated custody: %s", readTestFile(t, out))
	}
}

type countMultiLauncher struct {
	multiTestLauncher
	calls *int
}

func (l *countMultiLauncher) Invoke(ctx context.Context, e *driver.Engagement, b string) (*envelope.Envelope, error) {
	*l.calls++
	return l.multiTestLauncher.Invoke(ctx, e, b)
}
func TestAskMultiSeatSyntaxAndAttachmentTokenOwnership(t *testing.T) {
	for _, s := range []string{"codex,", "codex,,gemini", "codex,codex", " codex,gemini"} {
		if _, err := parseAskSeats(s); err == nil {
			t.Fatalf("accepted %q", s)
		}
	}
	jsonOut, args, err := classifyAskTokens([]string{"codex", "question", "--attach=--json", "--seats=gemini,codex"})
	if err != nil || jsonOut || len(args) != 4 {
		t.Fatalf("flag value ownership: %v %v %v", jsonOut, args, err)
	}
	paths, rest, err := extractAttachFlags([]string{"--attach=a", "--attach", "b", "--", "--attach=c"})
	if err != nil || strings.Join(paths, ",") != "a,b" || strings.Join(rest, ",") != "--,--attach=c" {
		t.Fatalf("attachment flags %v %v %v", paths, rest, err)
	}
}
func newTestOutput(t *testing.T) *os.File {
	t.Helper()
	f, e := os.CreateTemp(t.TempDir(), "output")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { f.Close() })
	return f
}
func readTestFile(t *testing.T, f *os.File) string {
	t.Helper()
	b, e := os.ReadFile(f.Name())
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}

func listMultiRows(root string) ([]registry.Row, error) {
	entries, e := os.ReadDir(root)
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	var rows []registry.Row
	for _, item := range entries {
		if strings.HasSuffix(item.Name(), ".json") {
			r, e := registry.Load(root, strings.TrimSuffix(item.Name(), ".json"))
			if e != nil {
				return nil, e
			}
			rows = append(rows, *r)
		}
	}
	return rows, nil
}

func TestAskMultiMixedAndAllFailures(t *testing.T) {
	for _, scenario := range []struct {
		name, left, right string
		want              int
	}{{"mixed", "provider-failure", "", 0}, {"both-failed", "provider-failure", "provider-failure", 4}, {"both-refused", "provider-refusal", "provider-refusal", 3}} {
		t.Run(scenario.name, func(t *testing.T) {
			_, out, errout, _ := briefHarness(t, false, "")
			old := resolveAskLauncher
			t.Cleanup(func() { resolveAskLauncher = old })
			resolveAskLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
				mode := scenario.left
				if seat == "gemini" {
					mode = scenario.right
				}
				return &multiTestLauncher{seat: driver.SeatID(seat), askJSONTestLauncher: askJSONTestLauncher{mode: mode}}, model, effort, nil
			}
			if code := run([]string{"ask", "codex,gemini", "question", "--json"}, out, errout); code != scenario.want {
				t.Fatalf("code=%d want%d out=%s err=%s", code, scenario.want, readTestFile(t, out), readTestFile(t, errout))
			}
			var children []askPanelVoice
			if decodeAskPanelInto([]byte(readTestFile(t, out)), &children) != nil || len(children) != 2 {
				t.Fatalf("outcomes missing: %s", readTestFile(t, out))
			}
			if voiceError(children[0]) == nil {
				t.Fatal("child failure hidden")
			}
		})
	}
}

func TestAskMultiPreparationFailureReturnsEveryReservedChild(t *testing.T) {
	t.Run("blob-before-parent", func(t *testing.T) { testAskMultiEarlyFailure(t, false) })
	t.Run("parent-create", func(t *testing.T) { testAskMultiEarlyFailure(t, true) })
	t.Run("child-prepare", testAskMultiChildPreparationFailure)
}
func testAskMultiChildPreparationFailure(t *testing.T) {
	_, out, errout, root := briefHarness(t, false, "")
	t.Chdir(root)
	os.WriteFile(filepath.Join(root, "input"), []byte("snapshot"), 0600)
	old := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = old })
	providers := 0
	resolveAskLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		l := &multiTestLauncher{seat: driver.SeatID(seat)}
		if seat == "codex" {
			l.fenceHook = func() {
				rows, e := listMultiRows(filepath.Join(root, "registry"))
				if e != nil {
					t.Fatal(e)
				}
				for _, r := range rows {
					if r.ParentKind == "ask" {
						if e := os.MkdirAll(filepath.Join(root, "scratch", r.VoiceEngagementIDs[1], "attached"), 0700); e != nil {
							t.Fatal(e)
						}
					}
				}
			}
		}
		return &countMultiLauncher{multiTestLauncher: *l, calls: &providers}, model, effort, nil
	}
	code := run([]string{"ask", "codex,gemini", "question", "--attach=input", "--json"}, out, errout)
	if code == 0 || providers != 0 {
		t.Fatalf("partial preparation launched %d providers, code%d", providers, code)
	}
	var children []askPanelVoice
	if err := decodeAskPanelInto([]byte(readTestFile(t, out)), &children); err != nil || len(children) != 2 {
		t.Fatalf("missing reserved outcomes %s %v", readTestFile(t, out), err)
	}
	for _, c := range children {
		if c.EngagementID == "" || c.StillRunning || c.Error == nil {
			t.Fatalf("false running/hidden child %+v", c)
		}
	}
	rows, e := listMultiRows(filepath.Join(root, "registry"))
	if e != nil {
		t.Fatal(e)
	}
	for _, r := range rows {
		if r.State == registry.StateInvoking || r.State == registry.StateMinting {
			t.Fatalf("stranded row %+v", r)
		}
	}
	state, e := os.ReadFile(filepath.Join(root, "registry", ".ask-admissions.state"))
	if e != nil || !strings.Contains(string(state), children[0].EngagementID) || !strings.Contains(string(state), children[1].EngagementID) {
		t.Fatalf("failed reservation was refunded or hidden: %s %v", state, e)
	}
}

func testAskMultiEarlyFailure(t *testing.T, parentCreate bool) {
	for _, boundary := range []string{"api", "cli"} {
		t.Run(boundary, func(t *testing.T) {
			_, out, errout, root := briefHarness(t, false, "")
			t.Setenv("PEER_ASK_LIMIT", "2")
			providers := 0
			base := engage.AskOptions{Request: "question", Seat: "codex", RegistryRoot: filepath.Join(root, "registry"), BlobRoot: filepath.Join(root, "blobs"), EnvelopeRoot: filepath.Join(root, "envelopes"), ScratchRoot: filepath.Join(root, "scratch"), LogDir: filepath.Join(root, "events"), Stderr: errout}
			if parentCreate {
				base.BudgetClock = func() time.Time {
					if blobWritten(base.BlobRoot) {
						data, err := os.ReadFile(filepath.Join(base.RegistryRoot, ".ask-admissions.state"))
						if err != nil {
							t.Fatalf("read recorded plan reservation: %v", err)
						}
						var state struct {
							Plans []struct {
								PlanID string `json:"plan_id"`
							}
						}
						if err := json.Unmarshal(data, &state); err != nil || len(state.Plans) != 1 || state.Plans[0].PlanID == "" {
							t.Fatalf("decode recorded plan reservation: plans=%+v err=%v", state.Plans, err)
						}
						lockPath := filepath.Join(base.RegistryRoot, state.Plans[0].PlanID+".lock")
						if err := os.WriteFile(lockPath, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600); err != nil {
							t.Fatalf("hold parent registry lock: %v", err)
						}
					}
					return time.Now().UTC()
				}
			} else {
				os.WriteFile(base.BlobRoot, []byte("block"), 0600)
			}
			launchers := []driver.Launcher{&countMultiLauncher{multiTestLauncher: multiTestLauncher{seat: "codex"}, calls: &providers}, &countMultiLauncher{multiTestLauncher: multiTestLauncher{seat: "gemini"}, calls: &providers}}
			var parent, digest string
			var ids []string
			if boundary == "api" {
				second := base
				second.Seat = "gemini"
				plan, err := engage.MintAskPlan(context.Background(), []engage.AskOptions{base, second}, launchers)
				if err == nil || plan == nil || len(plan.Children) != 2 || plan.ParentReady || plan.ReservationState != "recorded" || len(plan.RequestSHA256) != 64 {
					t.Fatalf("lost known reservation identity: plan=%+v err=%v", plan, err)
				}
				parent, digest = plan.ParentID, plan.RequestSHA256
				for _, c := range plan.Children {
					ids = append(ids, c.EngagementID)
				}
			} else {
				code := runMultiAsk(out, errout, true, base, launchers, []string{"", ""}, []string{"", ""}, 0, false, askPanelInputs{}, func(string) {})
				unstarted, err := decodeAskPanel([]byte(readTestFile(t, out)))
				children := unstarted.Voices
				if code != exitTransactionError || err != nil || unstarted.State != "unstarted" || len(children) != 2 {
					t.Fatalf("early failure lost CLI custody: code%d out=%s err=%s", code, readTestFile(t, out), readTestFile(t, errout))
				}
				for i, c := range children {
					wantSeat := []string{"codex", "gemini"}[i]
					if c.Seat != wantSeat || c.StillRunning || c.Error == nil || c.Status != "error" || !strings.Contains(c.Error.Message, "reservation state=recorded;") || !strings.Contains(c.Error.Message, "no parent result address is confirmed") {
						t.Fatalf("false early failure output %+v", c)
					}
					if i == 0 {
						parent = unstarted.ParentEngagementID
						for _, word := range strings.Fields(c.Error.Message) {
							if strings.HasPrefix(word, "request_sha256=") {
								digest = strings.TrimSuffix(strings.TrimPrefix(word, "request_sha256="), ";")
							}
						}
					} else if !strings.Contains(c.Error.Message, "request_sha256="+digest+";") {
						t.Fatal("child reconciliation bindings disagree")
					}
					ids = append(ids, c.EngagementID)
				}
				if strings.Contains(readTestFile(t, errout), "peer result "+parent) {
					t.Fatal("invented parent result address before parent creation")
				}
			}
			if providers != 0 || parent == "" || ids[0] == "" || ids[1] == "" || ids[0] == ids[1] {
				t.Fatalf("starts/identities: %d %s %v", providers, parent, ids)
			}
			rows, e := listMultiRows(base.RegistryRoot)
			if e != nil || len(rows) != 0 {
				t.Fatalf("early failure fabricated rows: %+v %v", rows, e)
			}
			raw, e := os.ReadFile(filepath.Join(base.RegistryRoot, ".ask-admissions.state"))
			if e != nil {
				t.Fatal(e)
			}
			var state struct {
				Plans []struct {
					PlanID  string `json:"plan_id"`
					Digest  string `json:"request_sha256"`
					Charged int    `json:"charged_units"`
					Slots   []struct {
						ID string `json:"id"`
					} `json:"slots"`
				} `json:"plans"`
				Tickets []struct {
					Units int `json:"units"`
				} `json:"tickets"`
			}
			if json.Unmarshal(raw, &state) != nil || len(state.Plans) != 1 || len(state.Tickets) != 2 || state.Plans[0].PlanID != parent || state.Plans[0].Digest != digest || state.Plans[0].Charged != 2 || len(state.Plans[0].Slots) != 2 || state.Plans[0].Slots[0].ID != ids[0] || state.Plans[0].Slots[1].ID != ids[1] || state.Tickets[0].Units != 1 || state.Tickets[1].Units != 1 {
				t.Fatalf("custody does not match retained exact reservation: %s", raw)
			}
		})
	}
}

func TestAskMultiUncertainErrorCustodyIsNotAnAdmission(t *testing.T) {
	_, out, errout, _ := briefHarness(t, false, "")
	plan := &engage.AskPlan{ParentID: "eng_parent_owned", Children: []*engage.AskResult{{EngagementID: "eng_child_first"}, {EngagementID: "eng_child_second"}}, Options: []engage.AskOptions{{Seat: "codex"}, {Seat: "gemini"}}, RequestSHA256: strings.Repeat("a", 64), ReservationState: "uncertain"}
	cause := fmt.Errorf("wrapped: %w", &askbudget.Error{Code: "budget_io_error", Uncertain: true})
	if code := printUnstartedAskPlan(out, errout, true, plan, cause); code != exitTransactionError {
		t.Fatalf("uncertain custody became success: %d", code)
	}
	var unstarted struct {
		ParentEngagementID string                   `json:"parent_engagement_id"`
		State              string                   `json:"state"`
		Voices             []map[string]interface{} `json:"voices"`
	}
	if json.Unmarshal([]byte(readTestFile(t, out)), &unstarted) != nil || unstarted.State != "unstarted" || unstarted.ParentEngagementID != plan.ParentID || len(unstarted.Voices) != 2 {
		t.Fatalf("uncertain identities lost: %s", readTestFile(t, out))
	}
	children := unstarted.Voices
	for _, c := range children {
		detail, ok := c["error"].(map[string]interface{})
		if !ok {
			t.Fatalf("missing per-child reconciliation error: %+v", c)
		}
		message, ok := detail["message"].(string)
		if !ok {
			t.Fatalf("missing reconciliation message: %+v", detail)
		}
		if c["status"] != "error" || c["still_running"] != false || c["charged_units"] != nil || c["admitted"] != nil || !strings.Contains(message, "reservation state=uncertain; request_sha256="+plan.RequestSHA256+";") {
			t.Fatalf("uncertainty laundered into admission: %+v", c)
		}
	}
	if strings.Contains(readTestFile(t, errout), "peer result ") {
		t.Fatal("uncertain reservation invented parent result")
	}
}

func blobWritten(root string) bool {
	found := false
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}
