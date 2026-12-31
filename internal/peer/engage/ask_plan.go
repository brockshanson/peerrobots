package engage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"io/fs"
	"os"
	"reflect"
	"strconv"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type askPlanAdmitter func(context.Context, string, askbudget.AskPlanRequest, askbudget.Policy) (askbudget.AskPlanAdmission, error)

type AskPlanDispatch struct {
	Detached    bool
	WaitTimeout string
}

// AskPlanManifestEntry is one child of an ask plan as admission recorded it.
// The manifest is the parent's brief blob: a JSON array of these, with Go
// field names as keys, hashed into the plan grant's RequestSHA256. Adding a
// field is safe only with omitempty, or every existing plan digest changes.
type AskPlanManifestEntry struct {
	Dispatch             AskPlanDispatch
	Seat, Model, Request string
	Fence                fence.Request
	Attachments          []envelope.Attachment
	Synthesis            bool              `json:",omitempty"`
	External             *AskExternalVoice `json:",omitempty"`
	// Voice is omitted when nil, so a seat-list plan's manifest bytes, and
	// therefore its request digest, stay unchanged for a plan with no
	// voice identity.
	Voice *AskVoice `json:",omitempty"`
	// RoleSHA256 is omitted without a role, for the same reason.
	RoleSHA256 string `json:",omitempty"`
}

type AskExternalVoice struct {
	Label    string `json:"label"`
	SHA256   string `json:"sha256"`
	Bytes    int    `json:"bytes"`
	BlobPath string `json:"blob_path"`
}

// AskVoice is a panel voice's identity beyond its seat. The composed
// request already carries the persona and the frozen inputs; this record
// lets the panel object name each voice without re-parsing it.
type AskVoice struct {
	Persona            string `json:"persona,omitempty"`
	ContextSHA256      string `json:"context_sha256,omitempty"`
	ContextBytes       int    `json:"context_bytes,omitempty"`
	AnswerFormatSHA256 string `json:"answer_format_sha256,omitempty"`
	AnswerFormatBytes  int    `json:"answer_format_bytes,omitempty"`
}

// AskPlan retains the caller's ordered identity and request digest. A plan
// returned with an error is reconciliation evidence, never launch authority.
// Only a completely successful mint permits workers to claim minting rows.
type AskPlan struct {
	ParentID       string
	Children       []*AskResult
	Options        []AskOptions
	SynthesisID    string
	delegationID   string
	synthesisGrant *admissionrecord.PlanGrant
	// These fields preserve reconciliation identity; they never authorize a start.
	RequestSHA256    string
	ReservationState string // recorded or uncertain, set only by admission outcome
	ParentReady      bool
}

func MintAskPlan(ctx context.Context, options []AskOptions, launchers []driver.Launcher) (*AskPlan, error) {
	if len(options) < 2 || len(options) != len(launchers) {
		return nil, fmt.Errorf("ask plan needs matching multiple agents")
	}
	return mintAskPanel(ctx, options, launchers, nil, nil)
}

func MintAskPanel(ctx context.Context, options []AskOptions, launchers []driver.Launcher, external []AskExternalVoice) (*AskPlan, error) {
	if len(options) < 1 || len(options) != len(launchers) || len(options)+len(external) < 2 {
		return nil, fmt.Errorf("ask panel needs at least two voices and matching provider agents")
	}
	return mintAskPanel(ctx, options, launchers, external, nil)
}

func MintAskPanelWithSynthesis(ctx context.Context, options []AskOptions, launchers []driver.Launcher, external []AskExternalVoice, synthesis AskOptions) (*AskPlan, error) {
	if len(options) < 1 || len(options) != len(launchers) || len(options)+len(external) < 2 {
		return nil, fmt.Errorf("ask panel needs at least two voices and matching provider agents")
	}
	return mintAskPanel(ctx, options, launchers, external, &synthesis)
}

func mintAskPanel(ctx context.Context, options []AskOptions, launchers []driver.Launcher, external []AskExternalVoice, synthesis *AskOptions) (*AskPlan, error) {
	for i := range options {
		options[i] = normalizeAskOptions(options[i])
		rules, err := checkAskLaunch(options[i], launchers[i])
		if err != nil {
			return nil, err
		}
		options[i].rules = rules
	}
	parentID, err := idgen.NewEngagementID()
	if err != nil {
		return nil, err
	}
	delegationID, err := idgen.NewDelegationID()
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(options))
	for i := range ids {
		ids[i], err = idgen.NewEngagementID()
		if err != nil {
			return nil, err
		}
	}
	allIDs := append([]string(nil), ids...)
	synthesisID := ""
	if synthesis != nil {
		synthesisID, err = idgen.NewEngagementID()
		if err != nil {
			return nil, err
		}
		allIDs = append(allIDs, synthesisID)
	}
	manifest := make([]AskPlanManifestEntry, 0, len(options)+len(external))
	for _, o := range options {
		entry := AskPlanManifestEntry{Seat: o.Seat, Model: o.ModelRequested, Request: o.Request, Fence: o.FenceRequest, Dispatch: o.PlanDispatch, Voice: o.Voice}
		for _, a := range o.Attachments {
			entry.Attachments = append(entry.Attachments, a.Metadata)
		}
		if o.Role != nil {
			entry.RoleSHA256 = o.Role.SHA256
		}
		manifest = append(manifest, entry)
	}
	if synthesis != nil {
		manifest = append(manifest, AskPlanManifestEntry{Seat: synthesis.Seat, Model: synthesis.ModelRequested, Fence: synthesis.FenceRequest, Synthesis: true})
	}
	for _, voice := range external {
		externalVoice := voice
		manifest = append(manifest, AskPlanManifestEntry{Seat: "external_file", External: &externalVoice})
	}
	raw, _ := json.Marshal(manifest)
	sum := sha256.Sum256(raw)
	plan := &AskPlan{ParentID: parentID, Options: options, RequestSHA256: hex.EncodeToString(sum[:]), SynthesisID: synthesisID, delegationID: delegationID}
	for i, id := range ids {
		plan.Children = append(plan.Children, &AskResult{EngagementID: id, DelegationID: delegationID, EffortRequested: options[i].EffortRequested})
	}
	opts := options[0]
	getenv := opts.BudgetGetenv
	if getenv == nil {
		getenv = os.Getenv
	}
	policy, err := askbudget.ParseConfig(getenv)
	if err != nil {
		return nil, err
	}
	admit := opts.admitPlan
	if admit == nil {
		admit = (askbudget.Service{Clock: opts.BudgetClock}).AdmitAskPlan
	}
	admission, err := admit(ctx, opts.RegistryRoot, askbudget.AskPlanRequest{ParentID: parentID, Children: allIDs, RequestSHA256: hex.EncodeToString(sum[:])}, policy)
	if err != nil {
		return uncertainAskPlan(plan, err), err
	}
	if admission.Replay || !admission.Admitted {
		return nil, fmt.Errorf("ask plan reservation is not a fresh launch")
	}
	plan.ReservationState = "recorded"
	brief, err := writePlanBrief(opts.BlobRoot, raw)
	if err != nil {
		return plan, err
	}
	parent := &registry.Row{EngagementSchemaVersion: registry.SchemaVersion, EngagementID: parentID, DelegationID: delegationID, Name: "ask-plan-" + parentID[len(parentID)-6:], Verb: "ask", Source: opts.Source, Seat: "orchestrator", DriverTier: "process", Tenure: "bounded", Integration: "none", State: registry.StateInvoking, Brief: brief, Fence: fence.DegenerateProfile(), FenceBasis: fence.BasisNoInvocation, CreatedAt: askPlanParentCreatedAt(opts, &admission.Original), ParentKind: "ask", VoiceEngagementIDs: allIDs, Voices: len(allIDs), AskPlanGrant: &admission.Original, AskPlanRole: "parent"}
	if err := registry.Create(opts.RegistryRoot, parent); err != nil {
		return plan, err
	}
	plan.ParentReady = true
	plan.synthesisGrant = &admission.Original
	for i := range options {
		o := options[i]
		o.engagementID = ids[i]
		o.delegationID = delegationID
		o.askPlanGrant = &admission.Original
		o.askPlanRole = "ask_" + strconv.Itoa(i)
		normalized, row, _, refused, err := prepareAsk(ctx, o, launchers[i])
		if err != nil {
			for _, id := range allIDs {
				_, _ = registry.Update(opts.RegistryRoot, id, func(r *registry.Row) error {
					if r.State == registry.StateMinting {
						r.State = registry.StateError
					}
					return nil
				})
			}
			_, _ = registry.Update(opts.RegistryRoot, parentID, func(r *registry.Row) error { r.State = registry.StateError; return nil })
			return plan, fmt.Errorf("ask child %s preparation: %w", ids[i], err)
		}
		plan.Options[i] = normalized
		if refused != nil {
			plan.Children[i] = refused
		} else {
			plan.Children[i] = &AskResult{EngagementID: row.EngagementID, DelegationID: row.DelegationID, EffortRequested: row.EffortRequested}
		}
	}
	if len(plan.Children) > 0 {
		if child, e := registry.Load(opts.RegistryRoot, plan.Children[len(plan.Children)-1].EngagementID); e == nil {
			finalizeAskParent(opts.RegistryRoot, child)
		}
	}
	return plan, nil
}

func (p *AskPlan) MintSynthesis(ctx context.Context, opts AskOptions, launcher driver.Launcher) (*AskResult, error) {
	if p == nil || p.SynthesisID == "" || p.synthesisGrant == nil {
		return nil, fmt.Errorf("ask plan has no reserved synthesis")
	}
	opts.engagementID = p.SynthesisID
	opts.delegationID = p.delegationID
	opts.askPlanGrant = p.synthesisGrant
	opts.askPlanRole = "ask_" + strconv.Itoa(len(p.Children))
	minted, err := MintAskContext(ctx, opts, launcher)
	if err != nil {
		return minted, err
	}
	if parent, err := registry.Load(opts.RegistryRoot, p.ParentID); err != nil || parent.State != registry.StateInvoking {
		return nil, errors.New("the panel was stopped before its synthesis started")
	}
	return minted, nil
}

func askPlanParentCreatedAt(o AskOptions, grant *admissionrecord.PlanGrant) string {
	now := time.Now()
	if o.BudgetClock != nil {
		now = o.BudgetClock()
	}
	return clampToPlanGrant(now.UTC().Truncate(time.Second).Format(time.RFC3339), grant)
}

func writePlanBrief(root string, raw []byte) (registry.BriefRef, error) {
	r, e := blob.Write(root, raw)
	return registry.BriefRef{SHA256: r.SHA256, Path: r.Path, Bytes: r.Bytes}, e
}

func finalizeAskParent(root string, child *registry.Row) {
	if child.AskPlanGrant == nil || child.ParentEngagementID == nil {
		return
	}
	SettleAskPanel(root, *child.ParentEngagementID)
}

// SettleAskPanel ends a panel once none of its seats can still answer. It
// returns the ids of the seats that can.
func SettleAskPanel(root, parentID string) []string {
	return settleAskPanel(root, parentID, registry.PanelSynthesisSkipped(root, parentID))
}

func settleAskPanel(root, parentID string, ignoreMissing bool) []string {
	parent, err := registry.Load(root, parentID)
	if err != nil || parent.ParentKind != "ask" {
		return nil
	}
	success := false
	var open []string
	for _, id := range parent.VoiceEngagementIDs {
		row, e := registry.LoadForReading(root, id)
		if ignoreMissing && errors.Is(e, fs.ErrNotExist) {
			continue
		}
		if e != nil || row.State == registry.StateMinting || row.State == registry.StateInvoking {
			open = append(open, id)
			continue
		}
		if row.State == registry.StateIdle {
			success = true
		}
	}
	if len(open) > 0 {
		return open
	}
	_, _ = registry.Update(root, parent.EngagementID, func(r *registry.Row) error {
		if r.State == registry.StateInvoking {
			if success {
				r.State = registry.StateIdle
			} else {
				r.State = registry.StateError
			}
		}
		return nil
	})
	return nil
}

// ReadAskPlanManifest returns an ask parent's manifest, in child order. It
// refuses a manifest whose bytes no longer hash to the admitted digest, so a
// reader can never present children the plan did not admit.
func ReadAskPlanManifest(parent *registry.Row) ([]AskPlanManifestEntry, error) {
	if parent.AskPlanGrant == nil {
		return nil, fmt.Errorf("%s is not an ask plan parent", parent.EngagementID)
	}
	if err := parent.RefuseForeign(); err != nil {
		return nil, err
	}
	raw, err := fsutil.ReadLimited(parent.Brief.Path, fsutil.MaxSaved)
	if err != nil {
		return nil, fmt.Errorf("read ask plan manifest: %w", err)
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != parent.AskPlanGrant.RequestSHA256 {
		return nil, fmt.Errorf("ask plan manifest integrity failure")
	}
	return decodeAskPlanManifest(raw)
}

// PlannedAskVoice is one planned voice with the engagement id admission
// reserved for it. EngagementID is empty for a voice read from a file.
type PlannedAskVoice struct {
	AskPlanManifestEntry
	EngagementID string
}

// PlannedAskVoices returns every voice an ask parent planned, in plan order,
// including any with no row yet. When the manifest cannot be trusted it
// returns the parent row's reserved ids alone, with the error.
func PlannedAskVoices(parent *registry.Row) ([]PlannedAskVoice, error) {
	ids, _ := parent.PlannedVoiceIDs()
	manifest, err := ReadAskPlanManifest(parent)
	if err == nil {
		voices := make([]PlannedAskVoice, len(manifest))
		next := 0
		for i, entry := range manifest {
			voices[i].AskPlanManifestEntry = entry
			if entry.External == nil {
				if next >= len(ids) {
					err = fmt.Errorf("ask plan has an unreserved voice")
					break
				}
				voices[i].EngagementID = ids[next]
				next++
			}
		}
		if err == nil && next == len(ids) {
			return voices, nil
		}
		if err == nil {
			err = fmt.Errorf("ask plan is missing a reserved voice")
		}
	}
	fallback := make([]PlannedAskVoice, len(ids))
	for i, id := range ids {
		fallback[i].EngagementID = id
	}
	return fallback, err
}

func decodeAskPlanManifest(raw []byte) ([]AskPlanManifestEntry, error) {
	var manifest []AskPlanManifestEntry
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("ask plan manifest invalid: %w", err)
	}
	return manifest, nil
}

func verifyAskManifest(root string, row *registry.Row, brief []byte, launcher driver.Launcher) error {
	if row.AskPlanGrant == nil {
		return nil
	}
	if row.ParentEngagementID == nil || row.Workdir == nil {
		return fmt.Errorf("ask plan child missing durable binding")
	}
	parent, err := registry.Load(root, *row.ParentEngagementID)
	if err != nil {
		return err
	}
	raw, err := fsutil.ReadLimited(parent.Brief.Path, fsutil.MaxSaved)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != row.AskPlanGrant.RequestSHA256 || parent.Brief.SHA256 != row.AskPlanGrant.RequestSHA256 {
		return fmt.Errorf("ask plan manifest integrity failure")
	}
	manifest, err := decodeAskPlanManifest(raw)
	if err != nil {
		return err
	}
	index := -1
	for i, s := range row.AskPlanGrant.Slots {
		if s.ID == row.EngagementID {
			index = i
		}
	}
	if index < 0 || index >= len(manifest) {
		return fmt.Errorf("ask child absent from manifest")
	}
	m := manifest[index]
	if m.Seat != row.Seat || m.Model != row.ModelRequested || !reflect.DeepEqual(m.Fence, row.FenceRequest) || !reflect.DeepEqual(m.Attachments, row.Attachments) {
		return fmt.Errorf("ask child execution differs from manifest")
	}
	if m.Synthesis {
		return nil
	}
	ran, err := recordedRole(row)
	if err != nil {
		return err
	}
	if (ran == nil) != (m.RoleSHA256 == "") || (ran != nil && ran.SHA256 != m.RoleSHA256) {
		return fmt.Errorf("ask child role differs from manifest")
	}
	for _, inPrompt := range []bool{false, row.WebSearch} {
		preamble, err := attachmentPreamble(*row.Workdir, row.Attachments, inPrompt)
		if err != nil {
			return err
		}
		attachmentAndRequest := projectPreamble(row.Project, row.ReadLimit) + preamble + ran.Compose(m.Request)
		if string(brief) == briefArtifactPreambleForGrant(row.Fence, launcher, artifactPath(*row.Workdir, row.EngagementID))+attachmentAndRequest {
			return nil
		}
		legacyExpected := briefArtifactPreamble(launcher, artifactPath(*row.Workdir, row.EngagementID)) + attachmentAndRequest
		if row.Fence[fence.SlatFS].Enforcement != fence.Enforced && string(brief) == legacyExpected {
			return nil
		}
	}
	return fmt.Errorf("ask child brief differs from manifest")
}

// FailAskStart records a worker spawn failure without refunding its reservation.
func FailAskStart(root, id string) error {
	row, err := registry.Update(root, id, func(r *registry.Row) error {
		if r.State != registry.StateMinting {
			return fmt.Errorf("ask worker already started")
		}
		r.State = registry.StateError
		return nil
	})
	if err != nil {
		return err
	}
	finalizeAskParent(root, row)
	return nil
}

func uncertainAskPlan(plan *AskPlan, err error) *AskPlan {
	var admissionErr *askbudget.Error
	if errors.As(err, &admissionErr) && admissionErr.Uncertain {
		plan.ReservationState = "uncertain"
		return plan
	}
	return nil
}
