// Package resultjson provides the shared result object that `peer result
// --json`, `peer ask --json` and `peer nudge --json` write. MCP returns
// that same object unchanged, so the receipt belongs in the shared CLI
// object rather than a second MCP-only representation.
package resultjson

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/findings"
	"github.com/peerrobots/peerrobots/internal/peer/judge"
	"github.com/peerrobots/peerrobots/internal/peer/pricing"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

// Response names the captured blob. The response TEXT is carried inline
// rather than only the path, because the caller that wants structured
// output is usually the one that cannot follow a filesystem path (an MCP
// client, a remote orchestrator); digest_verified is a fact, not a promise,
// so a consumer can see that the check ran.
type Response struct {
	SHA256   string `json:"sha256"`
	Store    string `json:"store"`
	BlobPath string `json:"blob_path"`
	Bytes    int64  `json:"bytes"`
}

// FenceSummary makes the part of a recorded fence that is not enforced
// impossible to miss on a result read.  The full profile stays in the
// envelope; this projection is deliberately small enough for a caller that
// only receives result JSON (including MCP structuredContent).
type FenceSummary struct {
	Honor []HonorSlat `json:"honor"`
}

// HonorSlat identifies one requested resource dimension that the seat only
// promised to honour. Detail is provenance from the recorded profile, not a
// new explanation reconstructed by the reader.
type HonorSlat struct {
	Slat        fence.Slat        `json:"slat"`
	HonorReason fence.HonorReason `json:"honor_reason"`
	Detail      *string           `json:"detail,omitempty"`
}

// WaitOutcome reports how a timed wait ended, independent of the
// engagement's worker/lease state, receipt availability and digest
// integrity. Ended is "deadline" (the caller's own wait budget ran out),
// "changed" (a material status change ended the wait before any terminal
// producer boundary; reserved for a future readiness implementation) or
// "terminal" (the engagement reached a terminal producer boundary during
// the wait). This is the one definition of the shape: the CLI's own
// `peer result --wait` / `peer wait` JSON and the MCP peer_status /
// peer_result wait_seconds projection both serialize this type, so the two
// surfaces cannot drift into two different "wait" shapes.
type WaitOutcome struct {
	Ended    string `json:"ended"`
	WaitedMS int64  `json:"waited_ms"`
}

// Map re-expresses the outcome as the generic JSON value a decoded CLI
// object holds, for a caller that must set it onto a map[string]interface{}
// in place (an already-decoded structured result) rather than onto this
// package's own Output type.
func (w WaitOutcome) Map() map[string]interface{} {
	return map[string]interface{}{"ended": w.Ended, "waited_ms": w.WaitedMS}
}

type Output struct {
	// Truncated and Hint lead the object on purpose: some
	// MCP hosts (Claude Code, measured 2.1.317) hand the model only
	// structuredContent, never the text block, so the "this is not the whole
	// answer" signal must be a field the model reads before response_text.
	// Both are omitted on an unbounded or complete read, so those objects are
	// byte-identical to before.
	Truncated    bool           `json:"truncated,omitempty"`
	Hint         string         `json:"hint,omitempty"`
	DelegationID string         `json:"delegation_id,omitempty"`
	EngagementID string         `json:"engagement_id"`
	Turn         int            `json:"turn"`
	Seat         string         `json:"seat"`
	DriverTier   string         `json:"driver_tier,omitempty"`
	SeatSHA256   *string        `json:"seat_sha256,omitempty"`
	SeatVersion  *string        `json:"seat_version,omitempty"`
	AuthSource   string         `json:"auth_source,omitempty"`
	Verb         string         `json:"verb"`
	State        string         `json:"state"`
	Status       string         `json:"status"`
	Model        envelope.Model `json:"model"`
	// EffortRequested is the codex seat's resolved reasoning-effort override
	// (askseat.ResolveEffort), read from the registry row rather than the
	// envelope: effort has no "observed" counterpart the way Model does (no
	// provider transcript discloses it), so it does not belong in the
	// envelope's strictly-schema'd Model type. Empty for every seat but codex.
	EffortRequested    string                   `json:"effort_requested,omitempty"`
	Usage              envelope.Usage           `json:"usage"`
	Cost               pricing.Cost             `json:"cost"`
	ElapsedMS          *int64                   `json:"elapsed_ms"`
	WorktreeCaptureSHA string                   `json:"worktree_capture_sha,omitempty"`
	Response           *Response                `json:"response,omitempty"`
	VendorLog          *envelope.VendorLog      `json:"vendor_log,omitempty"`
	DigestVerified     *bool                    `json:"digest_verified"`
	ResponseText       *string                  `json:"response_text"`
	Error              *envelope.Error          `json:"error,omitempty"`
	LimitCheck         *envelope.LimitCheck     `json:"limit_check,omitempty"`
	HarvestedAt        *string                  `json:"harvested_at"`
	Admission          *Admission               `json:"admission,omitempty"`
	Synthesis          *registry.PanelSynthesis `json:"synthesis,omitempty"`
	Unreadable         *string                  `json:"unreadable,omitempty"`
	Selection          *Selection               `json:"selection,omitempty"`
	Receipt            Receipt                  `json:"receipt"`
	Fence              *FenceSummary            `json:"fence,omitempty"`
	// Wait is set only when this read itself performed a timed wait
	// (peer result --wait); absent on an ordinary read, so existing objects
	// stay byte-identical.
	Wait *WaitOutcome `json:"wait,omitempty"`
	// trust and warnings are on every object; page, next, next_call,
	// next_actions and retrieval_uri only on a bounded page.
	Trust        string             `json:"trust"`
	Warnings     []string           `json:"warnings"`
	Page         *Page              `json:"page,omitempty"`
	Next         *Next              `json:"next,omitempty"`
	NextCall     *NextCall          `json:"next_call,omitempty"`
	NextActions  []NextCall         `json:"next_actions,omitempty"`
	RetrievalURI string             `json:"retrieval_uri,omitempty"`
	Findings     *findings.Document `json:"findings,omitempty"`
	// Judge is set when this engagement is itself a verdict; LatestVerdict
	// when another engagement gave one on it.
	Judge         *judge.Document `json:"judge,omitempty"`
	LatestVerdict *LatestVerdict  `json:"latest_verdict,omitempty"`
	// Hosts that hand the model only structuredContent never see stderr hints.
	NextSteps      []NextStep `json:"next_steps,omitempty"`
	systemWarnings []string
	resumable      bool
	superseded     bool
}

type NextStep struct {
	Why string   `json:"why"`
	CLI string   `json:"cli"`
	MCP *MCPCall `json:"mcp,omitempty"`
}

type MCPCall struct {
	Tool      string            `json:"tool"`
	Arguments map[string]string `json:"arguments"`
}

// LatestVerdict points at the newest verdict on an answer. Current is false
// when it was given on another turn than the one shown.
type LatestVerdict struct {
	JudgeEngagementID string  `json:"judge_engagement_id"`
	JudgedTurn        int     `json:"judged_turn"`
	Current           bool    `json:"current"`
	Seat              string  `json:"seat"`
	Model             *string `json:"model"`
	SameFamily        *bool   `json:"same_family"`
	Verdict           string  `json:"verdict"`
	Confidence        string  `json:"confidence"`
	Checked           int     `json:"checked"`
	Disputed          int     `json:"disputed"`
	Unverifiable      int     `json:"unverifiable"`
	Missed            int     `json:"missed"`
}

// LatestVerdictOf summarizes a parsed verdict for the answer in turn.
func LatestVerdictOf(doc *judge.Document, turn int) *LatestVerdict {
	if doc == nil || doc.Verdict == nil {
		return nil
	}
	return &LatestVerdict{
		JudgeEngagementID: doc.Judge.EngagementID, JudgedTurn: doc.Judged.Turn, Current: doc.Judged.Turn == turn,
		Seat: doc.Judge.Seat, Model: doc.Judge.Model, SameFamily: doc.Judge.SameFamily,
		Verdict: *doc.Verdict, Confidence: *doc.Confidence, Checked: len(doc.Checks),
		Disputed: doc.Count(judge.Disputed), Unverifiable: doc.Count(judge.Unverifiable), Missed: len(doc.Missed),
	}
}

// JudgeNextStep is offered only on an ask's own answer; a verdict cannot be
// judged, and a hire is checked by its gates.
func JudgeNextStep(cliID, engagementID string) NextStep {
	return NextStep{Why: "have another agent check this answer", CLI: "peer judge " + cliID, MCP: &MCPCall{Tool: "peer_judge", Arguments: map[string]string{"id": engagementID}}}
}

const FollowUpPlaceholder = "<message>"

// Without a recorded session the seat would not remember the answer, so the
// follow-up is a fresh ask that quotes it.
func AnswerNextSteps(seat, delegationID, engagementID string, resumable bool, turn int) []NextStep {
	cliID := delegationID
	if cliID == "" {
		cliID = engagementID
	}
	followUp := NextStep{Why: "new ask; the agent won't see this answer, so quote what it needs", CLI: "peer ask " + seat + " -- '" + FollowUpPlaceholder + "'", MCP: &MCPCall{Tool: "peer_ask", Arguments: map[string]string{"seat": seat, "request": FollowUpPlaceholder}}}
	if resumable {
		followUp = NextStep{Why: "reply in the same session; the agent remembers this answer", CLI: "peer nudge " + cliID + " -- '" + FollowUpPlaceholder + "'", MCP: &MCPCall{Tool: "peer_steer", Arguments: map[string]string{"id": engagementID, "message": FollowUpPlaceholder}}}
	}
	return []NextStep{
		followUp,
		{Why: "read this answer again", CLI: "peer result " + cliID, MCP: &MCPCall{Tool: "peer_result", Arguments: map[string]string{"id": engagementID}}},
		AckStep("mark only this turn as seen after review", cliID, engagementID, turn),
	}
}

func (a *Admission) PanelID(member string) string {
	if a != nil && a.Role == "child" && resultread.ValidID(a.PlanID) && a.PlanID != member {
		return a.PlanID
	}
	return ""
}

func AckCommand(id string, turn int) string { return fmt.Sprintf("peer ack %s --turn=%d", id, turn) }

func AckStep(why, cliID, engagementID string, turn int) NextStep {
	return NextStep{Why: why, CLI: AckCommand(cliID, turn), MCP: &MCPCall{Tool: "peer_ack", Arguments: map[string]string{"id": engagementID, "turn": fmt.Sprint(turn)}}}
}

func Resumable(row *registry.Row) bool {
	if row == nil || row.RefuseChange() != nil || !row.Continuation.Usable() {
		return false
	}
	_, mcp := registry.MCPAdmissionOf(row)
	return !mcp
}

// ReceiptResponse is the response evidence that can leave a receipt. It is
// deliberately not Response: Store and BlobPath are local retrieval locators,
// not safe metadata for a caller that explicitly did not request the body.
type ReceiptResponse struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// ReceiptAttachment is the path-free identity of one caller-provided input.
type ReceiptAttachment struct {
	Name   string `json:"name,omitempty"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// MetadataReceipt is the `peer receipt` safety projection. Embedding Output
// keeps the shared result metadata canonical while its Response is replaced
// by the two-fact receipt projection. No other command serializes this type.
// (Not Receipt: that is the answerer/record/allowance line every Output
// carries.)
type MetadataReceipt struct {
	Output
	Response    *ReceiptResponse    `json:"response,omitempty"`
	VendorLog   *ReceiptResponse    `json:"vendor_log,omitempty"`
	ErrorCode   string              `json:"error_code,omitempty"`
	Source      *registry.Source    `json:"source,omitempty"`
	Attachments []ReceiptAttachment `json:"attachments,omitempty"`
	// BeadActor is the tracker identity a hire's bead writes carried.
	BeadActor string `json:"bead_actor,omitempty"`
	// Budget is present only for an ask's first turn. A RawMessage pointer
	// deliberately retains JSON null: missing custody must be distinguished
	// from a result surface that does not carry ask admission at all.
	Budget *json.RawMessage `json:"budget,omitempty"`
}

// Page bounds response_text to [offset, end_offset) of total_bytes.
type Page struct {
	Offset     int64 `json:"offset"`
	EndOffset  int64 `json:"end_offset"`
	MaxBytes   int   `json:"max_bytes"`
	TotalBytes int64 `json:"total_bytes"`
}

// NextArguments is the exact peer_result argument set that reads the
// following page. It deliberately excludes URI locators, which are not
// peer_result arguments under the strict MCP decoder.
type NextArguments struct {
	ID             string `json:"id"`
	Turn           int    `json:"turn"`
	Offset         int64  `json:"offset"`
	MaxBytes       int    `json:"max_bytes"`
	ExpectedSHA256 string `json:"expected_sha256"`
}

// NextCall is a typed recovery operation that an MCP client can invoke
// unchanged. Text advice and next_actions are both derived from this value.
type NextCall struct {
	Tool      string        `json:"tool"`
	Arguments NextArguments `json:"arguments"`
}

// Next remains the compatibility continuation metadata. It is not the exact
// peer_result argument set because it also carries a peer:// locator; use
// NextCall for a callable operation.
type Next struct {
	NextArguments
	URI string `json:"uri"`
}

// Selection is present only when the caller selected by recency. The
// engagement id is still machine-readable, but it alone cannot tell a
// recovering caller that selection was by recency rather than identity.
type Selection struct {
	Mode    string `json:"mode"`
	Message string `json:"message"`
}

const LatestSelectionSummary = "GUESS: this is the most recent captured result, not necessarily the run in question. Confirm the engagement id before treating it as the requested run."

// Admission mirrors status's narrow grant projection. The full stored grant
// includes request and capacity evidence that does not belong in a result.
type Admission struct {
	PlanID       string `json:"plan_id"`
	Role         string `json:"role"`
	MemberIndex  *int   `json:"member_index"`
	ChargedUnits int    `json:"charged_units"`
	GrantVersion int    `json:"grant_version"`
}

// Receipt is the small, host-facing account record attached to each completed
// CLI result. Peer cannot observe a provider account or plan, so those fields
// remain unknown rather than inheriting a surrounding deployment's identity.
type Receipt struct {
	Answerer       string `json:"answerer"`
	RecordLocation string `json:"record_location"`
	Allowance      string `json:"allowance"`
}

// NoAnswerCaptured is the answerer value for turns that ended without a
// provider response. Consumers use it to distinguish that case from a
// provider result whose body could not be verified or read.
const NoAnswerCaptured = "No answer was captured."

// ReceiptForSeat returns only facts Peer can establish from the resolved
// seat. Provider identity is known; account and plan type are not.
func ReceiptForSeat(seat string) Receipt {
	switch seat {
	case "codex":
		return Receipt{
			Answerer:       "OpenAI Codex; account: unknown; plan: unknown",
			RecordLocation: "This chat (if any), plus a local copy on this computer.",
			Allowance:      "Codex limits or API usage; not your ChatGPT chat allowance.",
		}
	case "gemini":
		return Receipt{
			Answerer:       "Google Gemini; account: unknown; plan: unknown",
			RecordLocation: "This chat (if any), plus a local copy on this computer.",
			Allowance:      "Gemini limits or API usage; account allowance unknown.",
		}
	case "claude":
		return Receipt{
			Answerer:       "Anthropic Claude; account: unknown; plan: unknown",
			RecordLocation: "This chat (if any), plus a local copy on this computer.",
			Allowance:      "Claude limits or API usage; account allowance unknown.",
		}
	case "copilot":
		return Receipt{
			Answerer:       "GitHub Copilot; account: unknown; plan: unknown",
			RecordLocation: "This chat (if any), plus a local copy on this computer.",
			Allowance:      "Copilot premium requests or AI credits; account allowance unknown.",
		}
	}
	return Receipt{
		Answerer:       "unknown; account: unknown; plan: unknown",
		RecordLocation: "This chat (if any), plus a local copy on this computer.",
		Allowance:      "unknown",
	}
}

func noAnswerReceipt() Receipt {
	return Receipt{
		Answerer:       NoAnswerCaptured,
		RecordLocation: "No provider answer record was captured.",
		Allowance:      "No provider allowance can be attributed to an answer.",
	}
}

func AdmissionOf(row *registry.Row) *Admission {
	if row == nil || row.AskPlanGrant == nil {
		return nil
	}
	g := row.AskPlanGrant
	out := &Admission{PlanID: g.PlanID, ChargedUnits: g.ChargedUnits, GrantVersion: g.GrantVersion}
	if row.AskPlanRole == "parent" && row.EngagementID == g.PlanID {
		out.Role = "parent"
		return out
	}
	for i, slot := range g.Slots {
		if slot.ID == row.EngagementID && slot.Role == row.AskPlanRole {
			out.Role = "child"
			out.MemberIndex = &i
			return out
		}
	}
	return nil
}

// Now is the read clock the cost estimate's rate validity is judged by. A
// test that pins estimate fields pins this, so it cannot turn into a time
// bomb when a rate row expires.
var Now = time.Now

// Base is the identity and metadata every result object starts from.
func Base(id string, row *registry.Row, env *envelope.Envelope, turn int, selectedByLatest bool) Output {
	receipt := ReceiptForSeat(env.Seat)
	if env.Response == nil {
		receipt = noAnswerReceipt()
	}
	out := Output{
		EngagementID:       id,
		DelegationID:       row.DelegationID,
		Turn:               turn,
		Seat:               env.Seat,
		DriverTier:         env.DriverTier,
		SeatSHA256:         env.SeatSHA256,
		SeatVersion:        env.SeatVersion,
		AuthSource:         env.AuthSource,
		Verb:               row.Verb,
		State:              string(row.State),
		Status:             string(env.Status),
		Model:              env.Model,
		EffortRequested:    row.EffortRequested,
		Usage:              env.Usage,
		Cost:               pricing.Of(env.Seat, env.Model, env.Usage, Now()),
		ElapsedMS:          ElapsedOf(env),
		WorktreeCaptureSHA: env.WorktreeCaptureSHA,
		Error:              env.Error,
		LimitCheck:         env.LimitCheck,
		HarvestedAt:        row.HarvestedAt,
		Admission:          AdmissionOf(row),
		Synthesis:          row.PanelSynthesis,
		Receipt:            receipt,
		resumable:          Resumable(row),
		superseded:         row != nil && row.Turns > env.Turn,
	}
	if selectedByLatest {
		out.Selection = &Selection{Mode: "latest_guess", Message: LatestSelectionSummary}
	}
	if env.Response != nil {
		out.Response = &Response{SHA256: env.Response.SHA256, Store: env.Response.Store, BlobPath: env.Response.BlobPath, Bytes: env.Response.Bytes}
	}
	if env.VendorLog != nil {
		out.VendorLog = env.VendorLog
	}
	return out
}

// ElapsedOf derives a turn's wall time from the envelope's RFC 3339 stamps.
func ElapsedOf(env *envelope.Envelope) *int64 {
	if env == nil {
		return nil
	}
	start, err := time.Parse(time.RFC3339Nano, env.StartedAt)
	if err != nil {
		return nil
	}
	end, err := time.Parse(time.RFC3339Nano, env.EndedAt)
	if err != nil || end.Before(start) {
		return nil
	}
	ms := end.Sub(start).Milliseconds()
	return &ms
}

// SafeMetadata removes the pieces of a metadata object that are not safe to
// hand to a caller who asked only for a receipt. It returns a receipt-only
// type so the shared result/ask/nudge/MCP Output remains byte-for-byte stable.
func SafeMetadata(out Output, budgets ...interface{}) MetadataReceipt {
	receipt := MetadataReceipt{Output: out}
	if len(budgets) > 0 {
		encoded, err := json.Marshal(budgets[0])
		if err == nil {
			budget := json.RawMessage(encoded)
			receipt.Budget = &budget
		}
	}
	if out.Response != nil {
		receipt.Response = &ReceiptResponse{SHA256: out.Response.SHA256, Bytes: out.Response.Bytes}
	}
	if out.VendorLog != nil {
		receipt.VendorLog = &ReceiptResponse{SHA256: out.VendorLog.SHA256, Bytes: out.VendorLog.Bytes}
	}
	// The embedded shared object must not retain local locators. This is also
	// checked directly, rather than relying only on JSON field precedence.
	receipt.Output.Response = nil
	receipt.Output.VendorLog = nil
	if out.Error != nil {
		receipt.ErrorCode = out.Error.Code
	}
	// The error message is provider-authored diagnostic text; retain its stable
	// code above but do not make it serializable through the embedded object.
	receipt.Output.Error = nil
	// resultread.Warnings labels provider text with this prefix. Do not erase
	// future recorded/system warnings merely because provider text is unsafe.
	receipt.Output.Warnings = withoutProviderWarnings(out.Warnings)
	return receipt
}

func withoutProviderWarnings(warnings []string) []string {
	filtered := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		if !strings.HasPrefix(warning, "provider_authored ") && !strings.HasPrefix(warning, resultread.PeerRefusalPrefix) {
			filtered = append(filtered, warning)
		}
	}
	return filtered
}

// ApplyPage records one verified page from resultread.ReadPage.
func (o *Output) ApplyPage(page *resultread.Page) {
	env := page.Envelope
	if env == nil || env.Response == nil {
		return
	}
	verified := page.DigestVerified
	text := page.Text
	o.DigestVerified, o.ResponseText = &verified, &text
	o.Page = &Page{Offset: page.Offset, EndOffset: page.EndOffset, MaxBytes: page.MaxBytes, TotalBytes: page.TotalBytes}
	digest := ""
	if page.Offset > 0 {
		digest = env.Response.SHA256
	}
	o.RetrievalURI = resultread.ResultURI(o.EngagementID, page.Turn, page.Offset, page.MaxBytes, digest)
	if page.NextOffset != nil {
		operation := NextCall{Tool: "peer_result", Arguments: NextArguments{ID: o.EngagementID, Turn: page.Turn, Offset: *page.NextOffset, MaxBytes: page.MaxBytes, ExpectedSHA256: env.Response.SHA256}}
		o.NextCall = &operation
		o.NextActions = []NextCall{operation}
		o.Next = &Next{NextArguments: operation.Arguments}
		o.Next.URI = resultread.ResultURI(o.Next.ID, o.Next.Turn, o.Next.Offset, o.Next.MaxBytes, o.Next.ExpectedSHA256)
		o.Truncated = true
		o.Hint = TruncatedHint(o.Page, operation)
	}
}

// TruncatedHint is the one-line continuation notice a bounded page carries.
// It names the MCP tool and the CLI verb, because the same object is the
// answer on both surfaces.
func TruncatedHint(page *Page, operation NextCall) string {
	next := operation.Arguments
	return fmt.Sprintf("RESPONSE TRUNCATED: response_text is bytes %d-%d of %d, not the whole answer. Read the rest with peer_result id %s turn %d offset %d expected_sha256 %s (CLI: peer result %s --turn %d --offset %d --expected-sha256 %s).",
		page.Offset, page.EndOffset, page.TotalBytes,
		next.ID, next.Turn, next.Offset, next.ExpectedSHA256,
		next.ID, next.Turn, next.Offset, next.ExpectedSHA256)
}

// Finish fills the fields every result object carries.
func (o *Output) Finish(env *envelope.Envelope) {
	o.Trust = resultread.TrustMetadata
	if o.ResponseText != nil {
		o.Trust = resultread.TrustProviderAuthored
	}
	o.NextSteps = nil
	if o.ResponseText != nil && o.Status == string(envelope.StatusSuccess) {
		o.NextSteps = AnswerNextSteps(o.Seat, o.DelegationID, o.EngagementID, o.resumable, o.Turn)
		if o.Verb == "ask" && !o.superseded {
			cliID := o.DelegationID
			if cliID == "" {
				cliID = o.EngagementID
			}
			o.NextSteps = slices.Insert(o.NextSteps, 1, JudgeNextStep(cliID, o.EngagementID))
		}
	}
	if parent := o.Admission.PanelID(o.EngagementID); parent != "" {
		o.NextSteps = append(o.NextSteps, NextStep{Why: "see the whole panel", CLI: "peer status " + parent, MCP: &MCPCall{Tool: "peer_status", Arguments: map[string]string{"id": parent}}})
	}
	o.Warnings = append(resultread.Warnings(env), o.systemWarnings...)
	o.Fence = HonorSummary(env.Fence)
	for _, slat := range o.FenceHonor() {
		o.Warnings = append(o.Warnings, honorWarning(slat))
	}
}

// AddWarning records a bounded, Peer-authored warning before Finish renders
// the result's stable warning set. Result JSON permits at most 2048 characters
// per warning, so callers cannot turn an incidental diagnostic into invalid
// wire output.
func (o *Output) AddWarning(warning string) {
	if warning != "" {
		o.systemWarnings = append(o.systemWarnings, boundedString(warning, maxResultWarningLength))
	}
}

// HonorSummary projects every honor slat in canonical fence order. It returns
// nil for a fully enforced profile so existing result objects stay compact.
func HonorSummary(profile fence.Profile) *FenceSummary {
	var honor []HonorSlat
	for _, slat := range fence.AllSlats {
		profile, ok := profile[slat]
		// ModeUnknown is DegenerateProfile's no-invocation placeholder, not
		// a requested slat. Its empty HonorReason must not become a disclosure.
		if !ok || profile.Enforcement != fence.Honor || profile.Mode == fence.ModeUnknown {
			continue
		}
		reason := profile.HonorReason
		if reason == "" {
			// An honor slat without a recorded classification is still a
			// downgrade. Preserve it as the defined unknown/unwired class rather
			// than dropping the disclosure at the result boundary.
			reason = fence.ReasonUnset
		}
		honor = append(honor, HonorSlat{Slat: slat, HonorReason: reason, Detail: boundedDetail(profile.Detail)})
	}
	if len(honor) == 0 {
		return nil
	}
	return &FenceSummary{Honor: honor}
}

func (o *Output) FenceHonor() []HonorSlat {
	if o.Fence == nil {
		return nil
	}
	return o.Fence.Honor
}

const (
	maxFenceDetailLength   = 2048
	maxResultWarningLength = 2048
)

func boundedDetail(detail *string) *string {
	if detail == nil || *detail == "" {
		return nil
	}
	value := boundedString(*detail, maxFenceDetailLength)
	return &value
}

const UnenforcedPrefix = "fence limit not enforced: "

func honorWarning(slat HonorSlat) string {
	detail := "no recorded detail"
	if slat.Detail != nil {
		detail = *slat.Detail
	}
	prefix := fmt.Sprintf(UnenforcedPrefix+"%s reason=%s; ", slat.Slat, slat.HonorReason)
	return prefix + boundedString(detail, maxResultWarningLength-len(prefix))
}

// boundedString truncates at a valid UTF-8 boundary. A byte bound is
// conservative for JSON Schema's character maxLength and also bounds the
// encoded output's input size.
func boundedString(value string, max int) string {
	if max <= 0 || len(value) <= max {
		return value
	}
	value = value[:max]
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

// WithBudget is the `peer ask --json` object: the result plus that ask's
// admission custody (the budget key is present even when null).
func WithBudget(o Output, budget interface{}) interface{} {
	return struct {
		Output
		Budget interface{} `json:"budget"`
	}{o, budget}
}

// Map re-expresses the object as the generic JSON value a decoded CLI
// object holds, for transports that carry it as structuredContent.
func Map(v interface{}) (map[string]interface{}, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out map[string]interface{}
	err = json.Unmarshal(data, &out)
	return out, err
}
