package judge

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

const recordDir = "judges"

// Record says which answer one judge engagement was asked about. The verdict
// is not stored: it is read from the judge's own digest-checked answer, so
// the two cannot disagree. Records live in a directory under the registry root:
// a copy of the registry keeps the links, and row listings skip directories.
type Record struct {
	JudgeEngagementID  string    `json:"judge_engagement_id"`
	JudgedEngagementID string    `json:"judged_engagement_id"`
	JudgedTurn         int       `json:"judged_turn"`
	AnswerSHA256       string    `json:"answer_sha256"`
	CriteriaSHA256     string    `json:"criteria_sha256,omitempty"`
	AttachmentsMissing []string  `json:"attachments_missing,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
}

// Roots are the state directories a read needs.
type Roots struct {
	Registry, Envelopes, Blobs string
}

func recordPath(registryRoot, judgeID string) string {
	return filepath.Join(registryRoot, recordDir, judgeID+".json")
}

// Save links a judge engagement to the answer it reviews. Call it before the
// judge starts, so a run that outlives its caller can still be read back.
func Save(registryRoot string, r Record) error {
	if !resultread.ValidID(r.JudgeEngagementID) || !resultread.ValidID(r.JudgedEngagementID) || r.AnswerSHA256 == "" {
		return errors.New("judge: incomplete record")
	}
	dir := filepath.Join(registryRoot, recordDir)
	if err := stateroot.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".judge-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return fsutil.RenameReplace(tmp.Name(), recordPath(registryRoot, r.JudgeEngagementID))
}

// Lookup returns the record for a judge engagement, or nil when id is not one.
func Lookup(registryRoot, id string) (*Record, error) {
	if !resultread.ValidID(id) {
		return nil, nil
	}
	data, err := fsutil.ReadFile(recordPath(registryRoot, id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("judge: read record %s: %w", id, err)
	}
	if r.JudgeEngagementID != id {
		return nil, fmt.Errorf("judge: record %s names another engagement", id)
	}
	return &r, nil
}

// Read builds the document for a judge engagement from its recorded turns.
// It uses the newest turn that holds a verdict, because a follow-up to the
// judge may answer in prose without taking back the verdict it gave.
func Read(roots Roots, r *Record) (Document, error) {
	judgeRow, err := registry.Load(roots.Registry, r.JudgeEngagementID)
	if err != nil {
		return Document{}, err
	}
	judged := Judged{EngagementID: r.JudgedEngagementID, Turn: r.JudgedTurn, AnswerSHA256: r.AnswerSHA256}
	var judgedRequested string
	if row, err := registry.Load(roots.Registry, r.JudgedEngagementID); err == nil {
		judged.Seat, judgedRequested = row.Seat, row.ModelRequested
	}
	if env, err := envelope.ReadTurn(roots.Envelopes, r.JudgedEngagementID, r.JudgedTurn); err == nil {
		judged.Seat, judged.Model = env.Seat, env.Model.Observed
	}
	by := Judge{EngagementID: r.JudgeEngagementID, Seat: judgeRow.Seat, Effort: judgeRow.EffortRequested}
	doc := Build(judged, by, nil, "")
	turns, err := envelope.Turns(roots.Envelopes, r.JudgeEngagementID)
	if err != nil {
		return Document{}, err
	}
	for i := len(turns) - 1; i >= 0; i-- {
		env, err := envelope.ReadTurn(roots.Envelopes, r.JudgeEngagementID, turns[i])
		if err != nil {
			return Document{}, err
		}
		turnDoc := readTurn(roots, judged, by, env)
		if i == len(turns)-1 || turnDoc.Status == StatusParsed {
			doc = turnDoc
		}
		if turnDoc.Status == StatusParsed {
			break
		}
	}
	doc.Judge.SameFamily = SameFamily(
		FamilyOf(judged.Seat, judged.Model, judgedRequested),
		FamilyOf(by.Seat, doc.Judge.Model, judgeRow.ModelRequested))
	doc.AttachmentsMissing = r.AttachmentsMissing
	return doc, nil
}

func readTurn(roots Roots, judged Judged, by Judge, env *envelope.Envelope) Document {
	by.Turn, by.Seat, by.Model = env.Turn, env.Seat, env.Model.Observed
	if env.Response == nil {
		why := ""
		if env.Error != nil {
			why = env.Error.Code + ": " + env.Error.Message
		}
		return Build(judged, by, nil, why)
	}
	body, ok, err := resultread.ReadBlobIn(roots.Blobs, env)
	if err != nil || !ok {
		why := "the judge's saved answer failed its integrity check"
		if err != nil {
			why = "the judge's saved answer is unreadable"
		}
		doc := Build(judged, by, nil, why)
		doc.Unreadable = true
		return doc
	}
	text := string(body)
	return Build(judged, by, &text, "")
}

// Latest returns the newest finished verdict about judgedID, or nil when
// there is none. A judge that has not answered yet is skipped.
// Engagement ids are time-ordered, which breaks a tie.
func Latest(roots Roots, judgedID string) (*Document, error) {
	entries, err := os.ReadDir(filepath.Join(roots.Registry, recordDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var found []*Record
	for _, e := range entries {
		id, isRecord := strings.CutSuffix(e.Name(), ".json")
		if e.IsDir() || !isRecord {
			continue
		}
		r, err := Lookup(roots.Registry, id)
		if err != nil {
			return nil, err
		}
		if r != nil && r.JudgedEngagementID == judgedID {
			found = append(found, r)
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if order := found[i].CreatedAt.Compare(found[j].CreatedAt); order != 0 {
			return order > 0
		}
		return found[i].JudgeEngagementID > found[j].JudgeEngagementID
	})
	for _, r := range found {
		doc, err := Read(roots, r)
		if err != nil {
			return nil, err
		}
		if doc.Status == StatusParsed {
			return &doc, nil
		}
	}
	return nil, nil
}

// Open reports whether doc, given by judgeRow, still asks its reader to act:
// it says revise or reject, the answer it judged is still that engagement's
// latest, and nobody has marked that answer as seen since. Marks
// are kept to the second, so one in the same second as the verdict counts as
// after it.
func Open(registryRoot string, judgeRow *registry.Row, doc Document) bool {
	if !doc.NeedsWork() {
		return false
	}
	judgeSeen := judgeRow.HarvestedAt != nil && *judgeRow.HarvestedAt != ""
	judged, err := registry.Load(registryRoot, doc.Judged.EngagementID)
	if err != nil {
		return !judgeSeen
	}
	if judged.Turns > doc.Judged.Turn {
		return false
	}
	if judged.HarvestedAt == nil || *judged.HarvestedAt == "" {
		return true
	}
	return !judgeSeen && seenBefore(*judged.HarvestedAt, judgeRow.LastTurnAt)
}

func seenBefore(mark string, verdictAt *string) bool {
	if verdictAt == nil {
		return true
	}
	seen, err := time.Parse(time.RFC3339Nano, mark)
	if err != nil {
		return true
	}
	at, err := time.Parse(time.RFC3339Nano, *verdictAt)
	return err != nil || seen.Before(at.Truncate(time.Second))
}

// FamilyOf names the vendor family behind a turn: from the model the seat
// reported, else the one requested, else the seat itself. Copilot serves
// several families, so with no model named its family is unknown ("").
func FamilyOf(seat string, observed *string, requested string) string {
	if observed != nil {
		if f := modelFamily(*observed); f != "" {
			return f
		}
	}
	if f := modelFamily(requested); f != "" {
		return f
	}
	return SeatFamily(seat)
}

// SeatFamily is the family a seat answers with by default.
func SeatFamily(seat string) string {
	switch seat {
	case "claude":
		return "claude"
	case "codex":
		return "openai"
	case "gemini":
		return "gemini"
	}
	return ""
}

func modelFamily(model string) string {
	model = strings.ToLower(model)
	switch {
	case strings.Contains(model, "claude"):
		return "claude"
	case strings.Contains(model, "gemini"):
		return "gemini"
	case strings.Contains(model, "gpt"), strings.Contains(model, "codex"),
		strings.HasPrefix(model, "o1"), strings.HasPrefix(model, "o3"), strings.HasPrefix(model, "o4"):
		return "openai"
	}
	return ""
}

// SameFamily compares two families, nil when either is unknown.
func SameFamily(a, b string) *bool {
	if a == "" || b == "" {
		return nil
	}
	same := a == b
	return &same
}
