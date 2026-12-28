package gate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func candidates(statuses ...string) []Candidate {
	result := make([]Candidate, len(statuses))
	for i, status := range statuses {
		result[i] = Candidate{EngagementID: "eng-" + string(rune('a'+i)), Seat: "codex", Status: status, Response: "response"}
	}
	return result
}

type fatalJudge struct{ t *testing.T }

func (j fatalJudge) Judge(context.Context, []Candidate) (int, string, error) {
	j.t.Fatal("judge must not be called for this shortcut")
	return 0, "", nil
}

type fixedJudge struct {
	winner    int
	reasoning string
	err       error
	calls     int
	received  []Candidate
}

func (j *fixedJudge) Judge(_ context.Context, got []Candidate) (int, string, error) {
	j.calls++
	j.received = append([]Candidate(nil), got...)
	return j.winner, j.reasoning, j.err
}

func TestPick_ZeroCandidates_G1(t *testing.T) {
	if _, err := Pick(context.Background(), nil, fatalJudge{t}); err == nil {
		t.Fatal("expected no-candidates error")
	}
}

func TestPick_OneCandidateSkipsJudge_G2(t *testing.T) {
	decision, err := Pick(context.Background(), candidates("error"), fatalJudge{t})
	if err != nil || decision.WinnerIndex != 0 || decision.Source != "single-success" {
		t.Fatalf("got decision=%+v err=%v", decision, err)
	}
}

func TestPick_ZeroSuccessesSkipsJudge_G3(t *testing.T) {
	decision, err := Pick(context.Background(), candidates("error", "refused"), fatalJudge{t})
	if !errors.Is(err, ErrNoneFinished) {
		t.Fatalf("got decision=%+v err=%v", decision, err)
	}
}

func TestPick_SoleSuccessAtNonzeroIndexSkipsJudge_G4(t *testing.T) {
	decision, err := Pick(context.Background(), candidates("error", "refused", "success"), fatalJudge{t})
	if err != nil || decision.WinnerIndex != 2 || decision.Source != "single-success" {
		t.Fatalf("got decision=%+v err=%v", decision, err)
	}
}

func TestPick_MultipleSuccessesWithoutJudgeIsHonestFallback_G5(t *testing.T) {
	decision, err := Pick(context.Background(), candidates("error", "success", "success"), nil)
	if err != nil || decision.WinnerIndex != 1 || decision.Source != "no-success-fallback" {
		t.Fatalf("got decision=%+v err=%v", decision, err)
	}
}

func TestPick_JudgeReceivesFullCandidateList_G6(t *testing.T) {
	input := candidates("error", "success", "success")
	judge := &fixedJudge{winner: 2, reasoning: "candidate 2 wins"}
	decision, err := Pick(context.Background(), input, judge)
	if err != nil || decision.WinnerIndex != 2 || decision.Source != "claude-judge" {
		t.Fatalf("got decision=%+v err=%v", decision, err)
	}
	if judge.calls != 1 || len(judge.received) != len(input) || judge.received[0] != input[0] || judge.received[2] != input[2] {
		t.Fatalf("judge must be called once with full list, calls=%d received=%+v", judge.calls, judge.received)
	}
}

func TestPick_RejectsOutOfRangeJudgeIndexes_G7(t *testing.T) {
	input := candidates("success", "success")
	for _, index := range []int{-1, len(input), len(input) + 1} {
		t.Run(string(rune('0'+index+1)), func(t *testing.T) {
			if _, err := Pick(context.Background(), input, &fixedJudge{winner: index}); err == nil {
				t.Fatalf("expected out-of-range error for %d", index)
			}
		})
	}
}

func TestPick_WrapsJudgeError_G8(t *testing.T) {
	want := errors.New("judge unavailable")
	_, err := Pick(context.Background(), candidates("success", "success"), &fixedJudge{err: want})
	if !errors.Is(err, want) || !strings.Contains(err.Error(), "gate: judge") {
		t.Fatalf("expected wrapped judge error, got %v", err)
	}
}

func judgeReply(t *testing.T, result string) []byte {
	t.Helper()
	data, err := json.Marshal(struct {
		Result string `json:"result"`
	}{Result: result})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParseJudgeReply_G9(t *testing.T) {
	for _, test := range []struct {
		name    string
		reply   []byte
		want    int
		reason  string
		wantErr bool
	}{
		{name: "bare JSON", reply: judgeReply(t, `{"winner_index":2,"reasoning":"best"}`), want: 2, reason: "best"},
		{name: "json fenced", reply: judgeReply(t, "```json\n{\"winner_index\":1,\"reasoning\":\"fenced\"}\n```"), want: 1, reason: "fenced"},
		{name: "bare fenced", reply: judgeReply(t, "```\n{\"winner_index\":0,\"reasoning\":\"bare fence\"}\n```"), want: 0, reason: "bare fence"},
		{name: "whitespace", reply: judgeReply(t, " \n {\"winner_index\":3,\"reasoning\":\"trimmed\"} \t\n"), want: 3, reason: "trimmed"},
		{name: "unparseable envelope", reply: []byte("{"), wantErr: true},
		{name: "prose decision", reply: judgeReply(t, "I choose candidate one"), wantErr: true},
		{name: "negative index", reply: judgeReply(t, `{"winner_index":-1,"reasoning":"bad"}`), wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			winner, reasoning, err := parseJudgeReply(test.reply)
			if test.wantErr {
				if err == nil {
					t.Fatal("expected parse error")
				}
				return
			}
			if err != nil || winner != test.want || reasoning != test.reason {
				t.Fatalf("got winner=%d reasoning=%q err=%v", winner, reasoning, err)
			}
		})
	}
}

func TestDestroy_OnlyAllowlistedNonTestCallers_G10(t *testing.T) {
	destroyAllowlist := map[string]bool{
		filepath.Join("internal", "peer", "reaper", "worktree_reap.go"): true,
	}
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate test source")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))
	for _, tree := range []string{"internal", "cmd"} {
		scanRoot := filepath.Join(repoRoot, tree)
		err := filepath.WalkDir(scanRoot, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				// A fixture can remove a directory after its parent was read.
				if path != scanRoot && entry != nil && entry.IsDir() && errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !strings.Contains(string(data), "worktree.Destroy(") {
				return nil
			}
			rel, relErr := filepath.Rel(repoRoot, path)
			if relErr != nil {
				rel = path
			}
			if !destroyAllowlist[rel] {
				t.Errorf("non-allowlisted Destroy caller found in %s", path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("scan %s: %v", tree, err)
		}
	}
}

func TestPick_RefusesAWinnerThatDidNotFinish(t *testing.T) {
	for winner, ok := range []bool{false, true, true} {
		got, err := Pick(context.Background(), candidates("error", "success", "success"), &fixedJudge{winner: winner})
		if (err == nil) != ok || ok && got.WinnerIndex != winner {
			t.Errorf("judge picked %d: %+v, %v", winner, got, err)
		}
	}
}
