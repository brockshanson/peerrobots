package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
)

const (
	hireLandEnv                   = "PEER_MCP_HIRE_LAND"
	peerHireReviewOutputSchemaRef = "https://peerrobots/schemas/peer-hire-harvest.v1.json"
	peerHireLandOutputSchemaRef   = "https://peerrobots/schemas/peer-hire-land.v1.json"
	peerHireAbandonSchemaRef      = "https://peerrobots/schemas/peer-hire-abandon.v1.json"
	defaultHireDiffBytes          = 64 << 10
	maxHireDiffBytes              = 1 << 20
	maxHireDiffOffset             = 32 << 20
)

var peerHireReviewTool = tool{
	Name:         "peer_hire_review",
	Title:        "Review hired work",
	Description:  "Review every voice in a hire without changing it. Returns the recorded winner, base and voice commits, diffstats, worktree state and errors. To read part of a diff, name diff_voice and optionally max_bytes and offset.",
	Annotations:  map[string]bool{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
	OutputSchema: cliOutputSchema(peerHireReviewOutputSchemaRef),
	InputSchema: map[string]interface{}{"type": "object", "required": []string{"plan_id"}, "properties": map[string]interface{}{
		"plan_id":    map[string]interface{}{"type": "string", "minLength": 1, "description": "The hire plan or voice engagement id."},
		"diff_voice": map[string]interface{}{"type": "string", "minLength": 1, "description": "Optional voice engagement id whose diff to page."},
		"max_bytes":  map[string]interface{}{"type": "integer", "minimum": 1, "maximum": maxHireDiffBytes, "description": "Maximum decoded diff bytes; requires diff_voice."},
		"offset":     map[string]interface{}{"type": "integer", "minimum": 0, "maximum": maxHireDiffOffset - 1, "description": "Byte offset in the selected voice's diff; requires diff_voice."},
	}, "additionalProperties": false},
}

var peerHireLandTool = tool{
	Name:         "peer_hire_land",
	Title:        "Land hired work",
	Description:  "Preview and, only after the host confirms the server's exact preview, fast-forward one hire voice onto its recorded local base, close its bead, archive its worktrees and remove the landed worktree. Defaults to the recorded winner or sole voice; voice explicitly overrides that choice. Never pushes.",
	Annotations:  map[string]bool{"readOnlyHint": false, "destructiveHint": true, "idempotentHint": false, "openWorldHint": false},
	Meta:         map[string]interface{}{"anthropic/requiresUserInteraction": true},
	OutputSchema: cliOutputSchema(peerHireLandOutputSchemaRef),
	InputSchema: map[string]interface{}{"type": "object", "required": []string{"plan_id"}, "properties": map[string]interface{}{
		"plan_id": map[string]interface{}{"type": "string", "minLength": 1, "description": "The hire plan or voice engagement id."},
		"voice":   map[string]interface{}{"type": "string", "minLength": 1, "description": "Optional member voice engagement id to land instead of the recorded winner."},
	}, "additionalProperties": false},
}

var peerHireAbandonTool = tool{
	Name:         "peer_hire_abandon",
	Title:        "Abandon a hire",
	Description:  "After host confirmation, stop a hire without selecting a winner, archive and remove its voice worktrees, and leave its bead open.",
	Annotations:  map[string]bool{"readOnlyHint": false, "destructiveHint": true, "idempotentHint": false, "openWorldHint": false},
	Meta:         map[string]interface{}{"anthropic/requiresUserInteraction": true},
	OutputSchema: cliOutputSchema(peerHireAbandonSchemaRef),
	InputSchema: map[string]interface{}{"type": "object", "required": []string{"plan_id"}, "properties": map[string]interface{}{
		"plan_id": map[string]interface{}{"type": "string", "minLength": 1, "description": "The family plan engagement id to abandon. Voice engagement ids are refused."},
	}, "additionalProperties": false},
}

type hireReviewArgs struct {
	PlanID    string `json:"plan_id"`
	DiffVoice string `json:"diff_voice"`
	MaxBytes  *int   `json:"max_bytes"`
	Offset    *int   `json:"offset"`
}

type hireLandToolArgs struct {
	PlanID string `json:"plan_id"`
	Voice  string `json:"voice"`
}

type hireAbandonArgs struct {
	PlanID string `json:"plan_id"`
}

type abandonVoiceSnapshot struct {
	EngagementID   string `json:"engagement_id"`
	Branch         string `json:"branch"`
	HeadOID        string `json:"head_oid"`
	State          string `json:"state"`
	WorktreeAbsent bool   `json:"worktree_missing"`
}

type abandonSnapshot struct {
	PlanID string                 `json:"plan_id"`
	BeadID *string                `json:"bead_id"`
	Voices []abandonVoiceSnapshot `json:"voices"`
}

func (s *Server) hireLifecycleListed() bool {
	return s.hireListed() && s.hireLifecycleOptedIn()
}

func (s *Server) hireLifecycleOptedIn() bool {
	return strings.TrimSpace(s.cfg.Getenv(hireLandEnv)) == "1"
}

func listedHireTool(lifecycle bool) tool {
	t := peerHireTool
	if !lifecycle {
		return t
	}
	old := "No MCP tool finishes a hire; review and land it in a terminal: " + hireCloseoutSteps + "."
	t.Description = strings.Replace(t.Description, old, "Finish the hire with peer_hire_review, then peer_hire_land after inspecting the chosen voice, or peer_hire_abandon.", 1)
	return t
}

func (s *Server) callHireReview(ctx context.Context, raw json.RawMessage) *toolResult {
	if !s.hireListed() {
		return errorResult("peer_hire_review: not enabled on this server; it requires PEER_MCP_EXPERIMENTAL=1 and a server that can hire. Nothing was read.")
	}
	argv, err := hireReviewArgv(raw)
	if err != nil {
		return errorResult("peer_hire_review: " + err.Error())
	}
	result, _ := s.callHireLifecycleCLI(ctx, peerHireReviewTool.Name, argv, false)
	return result
}

func hireReviewArgv(raw json.RawMessage) ([]string, error) {
	var a hireReviewArgs
	if err := decodeStrict(raw, &a); err != nil {
		return nil, fmt.Errorf("invalid arguments: %v", err)
	}
	if strings.TrimSpace(a.PlanID) == "" || !notFlag(a.PlanID) {
		return nil, errors.New(`requires "plan_id" as an engagement id, not a flag`)
	}
	if !notFlag(a.DiffVoice) {
		return nil, errors.New("diff_voice must be an engagement id, not a flag")
	}
	if a.DiffVoice == "" && (a.MaxBytes != nil || a.Offset != nil) {
		return nil, errors.New("max_bytes and offset require diff_voice")
	}
	argv := []string{"hire", "harvest", a.PlanID, "--json"}
	if a.DiffVoice == "" {
		return argv, nil
	}
	argv = append(argv, "--diff-voice", a.DiffVoice)
	offset := 0
	if a.Offset != nil {
		offset = *a.Offset
		if offset < 0 || offset >= maxHireDiffOffset {
			return nil, fmt.Errorf("offset must be 0..%d", maxHireDiffOffset-1)
		}
	}
	maxBytes := defaultHireDiffBytes
	if a.MaxBytes != nil {
		maxBytes = *a.MaxBytes
		if maxBytes < 1 || maxBytes > maxHireDiffBytes {
			return nil, fmt.Errorf("max_bytes must be 1..%d", maxHireDiffBytes)
		}
	} else if remaining := maxHireDiffOffset - offset; maxBytes > remaining {
		maxBytes = remaining
	}
	if offset > maxHireDiffOffset-maxBytes {
		return nil, errors.New("offset and max_bytes exceed the maximum diff page range")
	}
	argv = append(argv, "--max-bytes", strconv.Itoa(maxBytes))
	if a.Offset != nil {
		argv = append(argv, "--offset", strconv.Itoa(offset))
	}
	return argv, nil
}

func (s *Server) callHireLifecycleCLI(ctx context.Context, toolName string, args []string, uncancellable bool) (*toolResult, map[string]interface{}) {
	if s.cfg.RunCLI == nil {
		return errorResult(toolName + ": CLI boundary unavailable"), nil
	}
	if uncancellable && !s.claimUncancellable(ctx) {
		return errorResult(toolName + ": cancelled by the client before it started"), nil
	}
	out, diag, runErr := s.cfg.RunCLI(ctx, args)
	structured, decodeErr := decodeCLIJSON(out)
	if decodeErr != nil {
		if runErr != nil {
			return errorResult(cliFailureText(toolName, args, nil, diag, runErr)), nil
		}
		return errorResult(fmt.Sprintf("%s: peer %s returned invalid JSON: %v", toolName, strings.Join(args[:min(2, len(args))], " "), decodeErr)), nil
	}
	text, marshalErr := json.MarshalIndent(structured, "", "  ")
	if marshalErr != nil {
		return errorResult(toolName + ": could not render the result: " + marshalErr.Error()), nil
	}
	result := &toolResult{Content: []contentBlock{{Type: "text", Text: string(text)}}, StructuredContent: structured}
	if runErr != nil || lifecycleStructuredFailure(structured) {
		result.IsError = true
		if runErr != nil {
			result.Content[0].Text = cliFailureText(toolName, args, structured, diag, runErr)
		}
	}
	return result, structured
}

func lifecycleStructuredFailure(structured map[string]interface{}) bool {
	switch structured["kind"] {
	case "cli_error":
		return true
	case "hire_land_receipt":
		bead, _ := structured["bead"].(map[string]interface{})
		if bead["error"] != nil || bead["status"] == "close_unconfirmed" {
			return true
		}
		for _, raw := range harvestInterfaces(structured, "worktrees") {
			worktree, _ := raw.(map[string]interface{})
			id, _ := worktree["engagement_id"].(string)
			status, _ := worktree["status"].(string)
			proof, _ := worktree["proof"].(string)
			branch, _ := worktree["branch"].(string)
			if id == "" || (status != "kept" && status != "absent" && status != "removed") ||
				((status == "kept" || status == "removed") && proof != "archived") || (status == "absent" && proof != "archived" && proof != "none") ||
				(branch != "branch_kept" && branch != "branch_deleted") || (branch == "branch_deleted" && status != "removed") {
				return true
			}
		}
	case "hire_abandon":
		if len(harvestInterfaces(structured, "warnings")) > 0 {
			return true
		}
		for _, raw := range harvestInterfaces(structured, "voices") {
			voice, _ := raw.(map[string]interface{})
			worktree, _ := voice["worktree"].(map[string]interface{})
			if worktree["removed"] != true && worktree["already_gone"] != true {
				return true
			}
		}
	}
	return false
}

func (s *Server) callHireLand(ctx context.Context, raw, params json.RawMessage, era requestEra) interface{} {
	if !s.hireLifecycleListed() {
		return errorResult("peer_hire_land: not enabled on this server; it requires PEER_MCP_EXPERIMENTAL=1, PEER_MCP_HIRE_LAND=1 and a server that can hire. Nothing was changed.")
	}
	var a hireLandToolArgs
	if err := decodeStrict(raw, &a); err != nil {
		return errorResult(fmt.Sprintf("peer_hire_land: invalid arguments: %v", err))
	}
	if strings.TrimSpace(a.PlanID) == "" || !notFlag(a.PlanID) || !notFlag(a.Voice) {
		return errorResult(`peer_hire_land: requires "plan_id" and an optional voice engagement id; neither may be a flag`)
	}
	call := ConfirmationCall{Tool: peerHireLandTool.Name, Arguments: raw, Params: params, Era: era}
	if !s.lifecycleElicitationCapable(call) {
		return errorResult(peerHireLandTool.Name + ": " + confirmCodeUnavailable + ": " + ErrElicitationUnavailable.Error())
	}
	sealedBinding, continuing, err := s.continuationBinding(call)
	if err != nil {
		return errorResult(peerHireLandTool.Name + ": " + err.Error())
	}
	if continuing {
		originalID, originalDigest, ok := strings.Cut(string(sealedBinding), ":")
		if !ok || !validLandPreviewBinding(originalID, originalDigest) {
			return errorResult(peerHireLandTool.Name + ": " + confirmCodeBindingMismatch + ": sealed land preview binding is invalid")
		}
		decision, err := s.Confirm(ctx, call, Prompt{Message: "Apply the previously confirmed hire land preview " + originalID + "?", Binding: sealedBinding})
		if err != nil {
			return errorResult(peerHireLandTool.Name + ": " + err.Error())
		}
		if !decision.Accepted() {
			return lifecycleDeclined(peerHireLandTool.Name, "not landed", decision.Action)
		}
		result, _ := s.callHireLifecycleCLI(ctx, peerHireLandTool.Name, []string{"hire", "land", a.PlanID, "--apply", originalID, "--json"}, true)
		return result
	}
	preview, refused := s.landPreview(ctx, a)
	if refused != nil {
		return refused
	}
	message, err := landConfirmationMessage(preview)
	if err != nil {
		return errorResult(peerHireLandTool.Name + ": " + err.Error())
	}
	decision, err := s.Confirm(ctx, call, Prompt{Message: message, Binding: []byte(engage.HireLandBinding(preview))})
	if err != nil {
		return errorResult(peerHireLandTool.Name + ": " + err.Error())
	}
	if decision.Interim != nil {
		return decision.Interim
	}
	if !decision.Accepted() {
		return lifecycleDeclined(peerHireLandTool.Name, "not landed", decision.Action)
	}
	result, _ := s.callHireLifecycleCLI(ctx, peerHireLandTool.Name, []string{"hire", "land", a.PlanID, "--apply", preview.PreviewID, "--json"}, true)
	return result
}

func (s *Server) lifecycleElicitationCapable(call ConfirmationCall) bool {
	if call.Era == eraModern {
		return modernFormElicitationCapable(call.Params)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.legacyElicitation
}

func validLandPreviewBinding(id, digest string) bool {
	if !strings.HasPrefix(id, "lnd_") || len(id) != len("lnd_")+32 || len(digest) != 64 {
		return false
	}
	_, idErr := hex.DecodeString(strings.TrimPrefix(id, "lnd_"))
	_, digestErr := hex.DecodeString(digest)
	return idErr == nil && digestErr == nil
}

func (s *Server) continuationBinding(call ConfirmationCall) ([]byte, bool, error) {
	if call.Era != eraModern {
		return nil, false, nil
	}
	var continuation struct {
		RequestState string `json:"requestState"`
	}
	if err := json.Unmarshal(call.Params, &continuation); err != nil {
		return nil, false, confirmError(confirmCodeStateInvalid, "continuation fields are invalid")
	}
	if continuation.RequestState == "" {
		return nil, false, nil
	}
	state, err := s.confirm.inspect(call, continuation.RequestState)
	if err != nil {
		return nil, true, err
	}
	binding, err := base64.RawURLEncoding.DecodeString(state.Binding)
	if err != nil {
		return nil, true, confirmError(confirmCodeStateInvalid, "requestState binding is invalid")
	}
	return binding, true, nil
}

func (s *Server) landPreview(ctx context.Context, a hireLandToolArgs) (*engage.HireLandPreview, *toolResult) {
	argv := []string{"hire", "land", a.PlanID, "--preview", "--json"}
	if a.Voice != "" {
		argv = append(argv, "--voice", a.Voice)
	}
	previewResult, structured := s.callHireLifecycleCLI(ctx, peerHireLandTool.Name, argv, false)
	if previewResult.IsError {
		return nil, previewResult
	}
	raw, err := json.Marshal(structured)
	if err != nil {
		return nil, errorResult(peerHireLandTool.Name + ": could not read the preview: " + err.Error())
	}
	var preview engage.HireLandPreview
	if json.Unmarshal(raw, &preview) != nil || preview.Kind != "hire_land_preview" || !validLandPreviewBinding(preview.PreviewID, preview.EffectsDigest) {
		return nil, errorResult(peerHireLandTool.Name + ": peer hire land returned an invalid preview")
	}
	return &preview, nil
}

func landConfirmationMessage(preview *engage.HireLandPreview) (string, error) {
	choice := ""
	switch preview.VoiceSource {
	case "winner":
		choice = "recorded winner, not an override"
	case "sole_voice":
		choice = "sole voice, not an override"
	case "override":
		choice = "override of the recorded winner"
		if preview.RecordedWinner != nil {
			choice += " " + *preview.RecordedWinner
		}
	default:
		return "", fmt.Errorf("peer hire land returned unknown voice_source %q", preview.VoiceSource)
	}
	bead := ""
	switch preview.BeadAction {
	case "close":
		if preview.BeadID == nil || strings.TrimSpace(*preview.BeadID) == "" {
			return "", errors.New("peer hire land returned close bead action without a bead id")
		}
		bead = "close bead " + *preview.BeadID
	case "none":
		if preview.BeadID != nil {
			return "", errors.New("peer hire land returned no bead action with a bead id")
		}
		bead = "leave the bead unchanged"
	default:
		return "", fmt.Errorf("peer hire land returned unknown bead_action %q", preview.BeadAction)
	}
	worktrees := make([]string, 0, len(preview.Worktrees))
	for _, tree := range preview.Worktrees {
		disposition := tree.Disposition
		switch tree.Disposition {
		case "archive_and_keep":
			disposition = "will be archived and kept"
		case "archive_and_remove":
			disposition = "will be archived, then its worktree removed (ignored files included) and its branch deleted once merged; git refusing either keeps it"
		case "absent":
			disposition = "is already absent"
		default:
			return "", fmt.Errorf("peer hire land returned unknown worktree disposition %q", tree.Disposition)
		}
		worktrees = append(worktrees, fmt.Sprintf("%s at %s %s", tree.EngagementID, tree.Path, disposition))
	}
	return fmt.Sprintf("Land voice %s (%s) using preview %s onto %s? Base %s; voice %s; diffstat %d files, +%d/-%d. Effects: %s; worktrees [%s]. This changes only local state and never pushes.",
		preview.VoiceEngagementID, choice, preview.PreviewID, preview.BaseRef, preview.BaseOID, preview.VoiceOID,
		preview.Diffstat.Files, preview.Diffstat.Insertions, preview.Diffstat.Deletions, bead, strings.Join(worktrees, "; ")), nil
}

func lifecycleDeclined(toolName, outcome string, action DecisionAction) *toolResult {
	return &toolResult{Content: []contentBlock{{Type: "text", Text: fmt.Sprintf("%s: %s; host confirmation was %s.", toolName, outcome, action)}}}
}

func (s *Server) callHireAbandon(ctx context.Context, raw, params json.RawMessage, era requestEra) interface{} {
	if !s.hireLifecycleListed() {
		return errorResult("peer_hire_abandon: not enabled on this server; it requires PEER_MCP_EXPERIMENTAL=1, PEER_MCP_HIRE_LAND=1 and a server that can hire. Nothing was changed.")
	}
	var a hireAbandonArgs
	if err := decodeStrict(raw, &a); err != nil {
		return errorResult(fmt.Sprintf("peer_hire_abandon: invalid arguments: %v", err))
	}
	if strings.TrimSpace(a.PlanID) == "" || !notFlag(a.PlanID) {
		return errorResult(`peer_hire_abandon: requires "plan_id" as an engagement id, not a flag`)
	}
	call := ConfirmationCall{Tool: peerHireAbandonTool.Name, Arguments: raw, Params: params, Era: era}
	if !s.lifecycleElicitationCapable(call) {
		return errorResult(peerHireAbandonTool.Name + ": " + confirmCodeUnavailable + ": " + ErrElicitationUnavailable.Error())
	}
	if _, _, err := s.continuationBinding(call); err != nil {
		return errorResult(peerHireAbandonTool.Name + ": " + err.Error())
	}
	harvestResult, harvest := s.callHireLifecycleCLI(ctx, peerHireAbandonTool.Name, []string{"hire", "harvest", a.PlanID, "--json"}, false)
	if harvestResult.IsError {
		return harvestResult
	}
	snapshot, err := validatedAbandonSnapshot(a.PlanID, harvest)
	if err != nil {
		return errorResult(peerHireAbandonTool.Name + ": " + err.Error())
	}
	binding := abandonBinding(snapshot)
	decision, err := s.Confirm(ctx, call, Prompt{Message: abandonConfirmationMessage(snapshot), Binding: binding})
	if err != nil {
		return errorResult(peerHireAbandonTool.Name + ": " + err.Error())
	}
	if decision.Interim != nil {
		return decision.Interim
	}
	if !decision.Accepted() {
		return lifecycleDeclined(peerHireAbandonTool.Name, "not abandoned", decision.Action)
	}
	result, _ := s.callHireLifecycleCLI(ctx, peerHireAbandonTool.Name, []string{"hire", "kill", a.PlanID, "--remove-worktrees", "--json"}, true)
	return result
}

func validatedAbandonSnapshot(planID string, harvest map[string]interface{}) (abandonSnapshot, error) {
	for _, field := range []string{"parent_engagement_id", "family_engagement_id"} {
		value, ok := harvest[field].(string)
		if !ok || value != planID {
			return abandonSnapshot{}, fmt.Errorf("harvest %s must equal plan_id %q, got %v", field, planID, harvest[field])
		}
	}
	snapshot := abandonSnapshot{PlanID: planID}
	if value := harvest["bead_id"]; value != nil {
		beadID, ok := value.(string)
		if !ok || strings.TrimSpace(beadID) == "" {
			return abandonSnapshot{}, fmt.Errorf("harvest bead_id is invalid: %v", value)
		}
		snapshot.BeadID = &beadID
	}
	voices, ok := harvest["voices"].([]interface{})
	if !ok || len(voices) == 0 {
		return abandonSnapshot{}, errors.New("harvest returned no voice worktrees to confirm")
	}
	seen := make(map[string]bool, len(voices))
	for i, raw := range voices {
		voice, ok := raw.(map[string]interface{})
		if !ok {
			return abandonSnapshot{}, fmt.Errorf("harvest voice %d is not an object", i)
		}
		item := abandonVoiceSnapshot{}
		var valid bool
		item.EngagementID, valid = voice["engagement_id"].(string)
		if !valid || strings.TrimSpace(item.EngagementID) == "" || seen[item.EngagementID] {
			return abandonSnapshot{}, fmt.Errorf("harvest voice %d has an invalid or duplicate engagement_id", i)
		}
		seen[item.EngagementID] = true
		item.Branch, valid = voice["branch"].(string)
		if !valid || strings.TrimSpace(item.Branch) == "" {
			return abandonSnapshot{}, fmt.Errorf("harvest voice %s has no branch", item.EngagementID)
		}
		item.HeadOID, valid = voice["head_oid"].(string)
		if !valid || strings.TrimSpace(item.HeadOID) == "" {
			return abandonSnapshot{}, fmt.Errorf("harvest voice %s has no head_oid", item.EngagementID)
		}
		item.State, valid = voice["state"].(string)
		if !valid || strings.TrimSpace(item.State) == "" {
			return abandonSnapshot{}, fmt.Errorf("harvest voice %s has no state", item.EngagementID)
		}
		item.WorktreeAbsent, valid = voice["worktree_missing"].(bool)
		if !valid {
			return abandonSnapshot{}, fmt.Errorf("harvest voice %s has invalid worktree_missing", item.EngagementID)
		}
		snapshot.Voices = append(snapshot.Voices, item)
	}
	return snapshot, nil
}

func abandonBinding(snapshot abandonSnapshot) []byte {
	canonical, _ := json.Marshal(snapshot)
	digest := sha256.Sum256(canonical)
	return []byte("peer-hire-abandon/v1:" + hex.EncodeToString(digest[:]))
}

func abandonConfirmationMessage(snapshot abandonSnapshot) string {
	trees := make([]string, 0, len(snapshot.Voices))
	for _, voice := range snapshot.Voices {
		status := "will be archived, then removed if it remains safe and clean"
		if voice.WorktreeAbsent {
			status = "is already absent"
		}
		trees = append(trees, fmt.Sprintf("%s (%s at %s, state %s) %s", voice.EngagementID, voice.Branch, voice.HeadOID, voice.State, status))
	}
	bead := "none"
	if snapshot.BeadID != nil {
		bead = *snapshot.BeadID
	}
	return fmt.Sprintf("Abandon this hire? Worktrees [%s]. Dirty worktrees are archived and preserved rather than removed. Bead %s is released, not closed; no branch is landed and nothing is pushed.", strings.Join(trees, "; "), bead)
}

func harvestInterfaces(harvest map[string]interface{}, key string) []interface{} {
	items, _ := harvest[key].([]interface{})
	return items
}
