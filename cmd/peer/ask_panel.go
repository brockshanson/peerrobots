package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
	"github.com/peerrobots/peerrobots/internal/peer/pricing"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
)

// MCP structuredContent must be an object, so this is not an array.
type askPanelOutput struct {
	ParentEngagementID string           `json:"parent_engagement_id"`
	Verb               string           `json:"verb"`
	State              string           `json:"state"`
	Voices             []askPanelVoice  `json:"voices"`
	Context            *askPanelFileRef `json:"context"`
	AnswerFormat       *askPanelFileRef `json:"answer_format"`
	Total              askPanelTotal    `json:"total"`
	// Each voice's own warnings are in its result.
	Warnings      []string           `json:"warnings"`
	Hint          string             `json:"hint"`
	ReviewSkipped []string           `json:"review_skipped,omitempty"`
	Synthesis     *askPanelSynthesis `json:"synthesis,omitempty"`
}

type askPanelFileRef struct {
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
}

type askPanelVoice struct {
	Voice        int                   `json:"voice"`
	Persona      *string               `json:"persona"`
	EngagementID string                `json:"engagement_id"`
	Seat         string                `json:"seat"`
	Origin       string                `json:"origin,omitempty"`
	Label        *string               `json:"label,omitempty"`
	Testimony    bool                  `json:"testimony,omitempty"`
	AnswerSHA256 string                `json:"answer_sha256,omitempty"`
	ExternalText *string               `json:"external_text,omitempty"`
	Status       string                `json:"status"`
	StillRunning bool                  `json:"still_running"`
	Attachments  []envelope.Attachment `json:"attachments,omitempty"`
	Admission    *resultjson.Admission `json:"admission"`
	// Error is set only when no result could be read at all; a provider's
	// own error is Result.Error.
	Error  *envelope.Error    `json:"error,omitempty"`
	Result *resultjson.Output `json:"result"`
}

type askPanelSynthesis struct {
	EngagementID  string                          `json:"engagement_id,omitempty"`
	Seat          string                          `json:"seat"`
	ObservedModel string                          `json:"observed_model,omitempty"`
	Status        string                          `json:"status"`
	Error         string                          `json:"error,omitempty"`
	Voices        []registry.PanelVoiceProvenance `json:"voices"`
	Result        *resultjson.Output              `json:"result,omitempty"`
}

type askPanelTotal struct {
	Voices               int            `json:"voices"`
	Answered             int            `json:"answered"`
	Running              int            `json:"running"`
	Failed               int            `json:"failed"`
	Tokens               askPanelTokens `json:"tokens"`
	ChargedMicros        *int64         `json:"charged_micros"`
	ChargedKnownVoices   int            `json:"charged_known_voices"`
	ListEquivalentMicros *int64         `json:"list_equivalent_micros"`
	ListKnownVoices      int            `json:"list_known_voices"`
	CostBasis            string         `json:"cost_basis"`
}

// A counter is null when any finished voice did not report it; Complete says
// whether every finished voice reported usage at all.
type askPanelTokens struct {
	Input      *int64 `json:"input"`
	Output     *int64 `json:"output"`
	Thinking   *int64 `json:"thinking"`
	CacheRead  *int64 `json:"cache_read"`
	CacheWrite *int64 `json:"cache_write"`
	Complete   bool   `json:"complete"`
}

func collectAskPanel(parent *registry.Row, registryRoot, envelopeRoot string) (askPanelOutput, int) {
	out := askPanelOutput{ParentEngagementID: parent.EngagementID, Verb: "ask", State: "complete", Warnings: []string{}}
	manifest, err := engage.ReadAskPlanManifest(parent)
	if err != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("roles and shared inputs unavailable: %v", err))
		manifest = make([]engage.AskPlanManifestEntry, len(parent.VoiceEngagementIDs))
		for i, id := range parent.VoiceEngagementIDs {
			if row, loadErr := registry.LoadForReading(registryRoot, id); loadErr == nil {
				manifest[i].Seat = row.Seat
			}
		}
	}
	voiceIndex := 0
	for index, planned := range manifest {
		if planned.Synthesis {
			continue
		}
		if planned.External != nil {
			out.Voices = append(out.Voices, loadExternalPanelVoice(voiceIndex, planned))
			voiceIndex++
			continue
		}
		id := ""
		if index < len(parent.VoiceEngagementIDs) {
			id = parent.VoiceEngagementIDs[index]
		}
		out.Voices = append(out.Voices, loadPanelVoice(voiceIndex, id, planned, registryRoot, envelopeRoot))
		voiceIndex++
		// Every voice shares one context and outline; the first to record them is enough.
		if v := planned.Voice; v != nil && out.Context == nil && v.ContextSHA256 != "" {
			out.Context = &askPanelFileRef{SHA256: v.ContextSHA256, Bytes: v.ContextBytes}
		}
		if v := planned.Voice; v != nil && out.AnswerFormat == nil && v.AnswerFormatSHA256 != "" {
			out.AnswerFormat = &askPanelFileRef{SHA256: v.AnswerFormatSHA256, Bytes: v.AnswerFormatBytes}
		}
	}
	stored, synthesisErr := readPanelSynthesis(registryRoot, parent.EngagementID)
	if synthesisErr != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("synthesis unavailable: %v", synthesisErr))
	} else if stored != nil {
		out.Synthesis = loadPanelSynthesis(stored, registryRoot, envelopeRoot)
	}
	out.Total = panelTotal(out.Voices, out.Synthesis)
	id := parent.EngagementID
	if out.Total.Running > 0 {
		out.State = "running"
		out.Hint = fmt.Sprintf("%d of %d voices still running. peer wait %s, then peer result %s.", out.Total.Running, out.Total.Voices, id, id)
	} else {
		out.Hint = fmt.Sprintf("Done. peer result %s prints the panel; peer result <engagement_id> prints one voice.", id)
	}
	return out, panelExitCode(out.Voices)
}

func loadPanelVoice(index int, id string, planned engage.AskPlanManifestEntry, registryRoot, envelopeRoot string) askPanelVoice {
	v := askPanelVoice{Voice: index, EngagementID: id, Seat: planned.Seat, Origin: "provider", Attachments: planned.Attachments}
	if planned.Voice != nil && planned.Voice.Persona != "" {
		persona := planned.Voice.Persona
		v.Persona = &persona
	}
	row, err := registry.LoadForReading(registryRoot, id)
	if err != nil {
		v.Status, v.Error = "error", &envelope.Error{Code: "row_unreadable", Message: err.Error()}
		return v
	}
	v.Seat, v.Attachments, v.Admission = row.Seat, row.Attachments, resultjson.AdmissionOf(row)
	env, err := loadLatestOrRefusal(envelopeRoot, id)
	if err != nil {
		if row.State == registry.StateMinting || row.State == registry.StateInvoking {
			v.Status, v.StillRunning = "running", true
		} else {
			v.Status, v.Error = "error", &envelope.Error{Code: "result_unreadable", Message: err.Error()}
		}
		return v
	}
	body, digestOK, readErr := readResponseBlob(env)
	result, _ := buildResultJSON(id, row, env, env.Turn, body, digestOK, readErr, false)
	v.Status, v.Result = result.Status, &result
	if result.Response != nil {
		v.AnswerSHA256 = result.Response.SHA256
	}
	return v
}

func loadExternalPanelVoice(index int, planned engage.AskPlanManifestEntry) askPanelVoice {
	external := planned.External
	v := askPanelVoice{Voice: index, Seat: "external_file", Origin: "external_file", Testimony: true, Status: "success"}
	if external == nil {
		return v
	}
	label := external.Label
	v.Label, v.AnswerSHA256 = &label, external.SHA256
	data, err := fsutil.ReadFile(external.BlobPath)
	if err != nil || hashutil.SHA256Hex(data) != external.SHA256 {
		v.Status = "error"
		message := "the saved copy of the file is unreadable"
		if err != nil {
			message = err.Error()
		}
		v.Error = &envelope.Error{Code: "external_voice_unreadable", Message: message}
		return v
	}
	text := string(data)
	v.ExternalText = &text
	return v
}

func loadPanelSynthesis(stored *registry.PanelSynthesis, registryRoot, envelopeRoot string) *askPanelSynthesis {
	out := &askPanelSynthesis{EngagementID: stored.EngagementID, Seat: stored.Seat, ObservedModel: stored.ObservedModel, Status: stored.Status, Error: stored.Error, Voices: stored.Voices}
	if stored.EngagementID == "" {
		return out
	}
	row, err := registry.LoadForReading(registryRoot, stored.EngagementID)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	env, err := loadLatestOrRefusal(envelopeRoot, stored.EngagementID)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	body, digestOK, readErr := readResponseBlob(env)
	result, _ := buildResultJSON(stored.EngagementID, row, env, env.Turn, body, digestOK, readErr, false)
	out.Result = &result
	if result.Model.Observed != nil {
		out.ObservedModel = *result.Model.Observed
	}
	return out
}

func panelOutcome(v askPanelVoice) string {
	switch {
	case v.StillRunning:
		return "running"
	case v.ExternalText != nil:
		return "testimony"
	case v.Result == nil:
		return "failed"
	case v.Result.Status == string(envelope.StatusSuccess) && v.Result.ResponseText != nil:
		return "answered"
	case v.Result.Status == string(envelope.StatusRefused):
		return "refused"
	default:
		return "failed"
	}
}

func panelExitCode(voices []askPanelVoice) int {
	seen := map[string]bool{}
	for _, v := range voices {
		seen[panelOutcome(v)] = true
	}
	switch {
	case seen["answered"]:
		return exitOK
	case seen["running"]:
		return exitWaitTimeout
	case seen["failed"]:
		return exitProviderFailed
	case seen["refused"]:
		return exitRefused
	default:
		return exitTransactionError
	}
}

func panelTotal(voices []askPanelVoice, synthesis *askPanelSynthesis) askPanelTotal {
	t := askPanelTotal{Voices: len(voices)}
	// An unread result still spent tokens, so it counts as usage not captured.
	var usages []envelope.Usage
	var costs []pricing.Cost
	for _, v := range voices {
		switch panelOutcome(v) {
		case "answered":
			t.Answered++
		case "running":
			t.Running++
		case "testimony":
		default:
			t.Failed++
		}
		switch {
		case v.Result != nil:
			usages = append(usages, v.Result.Usage)
			costs = append(costs, v.Result.Cost)
		case !v.StillRunning:
			usages = append(usages, envelope.CaptureFailedUsage())
		}
	}
	if synthesis != nil && synthesis.Result != nil {
		usages = append(usages, synthesis.Result.Usage)
	}
	t.Tokens = askPanelTokens{
		Input:      sumUsageCounter(usages, func(u envelope.Usage) *int64 { return u.Input }),
		Output:     sumUsageCounter(usages, func(u envelope.Usage) *int64 { return u.Output }),
		Thinking:   sumUsageCounter(usages, func(u envelope.Usage) *int64 { return u.Thinking }),
		CacheRead:  sumUsageCounter(usages, func(u envelope.Usage) *int64 { return u.CacheRead }),
		CacheWrite: sumUsageCounter(usages, func(u envelope.Usage) *int64 { return u.CacheWrite }),
		Complete:   len(usages) > 0,
	}
	for _, u := range usages {
		if u.Availability != envelope.UsageReported {
			t.Tokens.Complete = false
		}
	}
	for _, c := range costs {
		if c.ChargedMicros != nil {
			t.ChargedKnownVoices++
		}
		if c.ListEquivalentMicros != nil {
			t.ListKnownVoices++
		}
	}
	t.CostBasis = fmt.Sprintf("charged known for %d of %d voices; list-equivalent known for %d of %d voices", t.ChargedKnownVoices, t.Voices, t.ListKnownVoices, t.Voices)
	if synthesis != nil && synthesis.Result != nil {
		cost := synthesis.Result.Cost
		costs = append(costs, cost)
		var missing []string
		if cost.ChargedMicros == nil {
			missing = append(missing, "charged")
		}
		if cost.ListEquivalentMicros == nil {
			missing = append(missing, "list-equivalent")
		}
		t.CostBasis += "; the synthesis is included"
		if len(missing) > 0 {
			t.CostBasis += ", but its " + strings.Join(missing, " and ") + " cost is not known"
		}
	}
	for _, c := range costs {
		t.ChargedMicros = addMicros(t.ChargedMicros, c.ChargedMicros)
		t.ListEquivalentMicros = addMicros(t.ListEquivalentMicros, c.ListEquivalentMicros)
	}
	return t
}

func addMicros(sum, more *int64) *int64 {
	if more == nil {
		return sum
	}
	total := *more
	if sum != nil {
		total += *sum
	}
	return &total
}

func sumUsageCounter(usages []envelope.Usage, counter func(envelope.Usage) *int64) *int64 {
	if len(usages) == 0 {
		return nil
	}
	var sum int64
	for _, u := range usages {
		v := counter(u)
		if v == nil {
			return nil
		}
		sum += *v
	}
	return &sum
}

func printAskChildren(stdout, stderr *os.File, jsonOut bool, parentID, registryRoot, envelopeRoot string, reviewSkipped ...string) int {
	parent, err := registry.LoadForReading(registryRoot, parentID)
	if err != nil {
		reportCLIError(stderr, "result", "parent unavailable", err)
		return exitTransactionError
	}
	panel, code := collectAskPanel(parent, registryRoot, envelopeRoot)
	panel.ReviewSkipped = reviewSkipped
	if jsonOut {
		if !writeAskPanelJSON(stdout, stderr, panel) {
			return exitTransactionError
		}
	} else {
		writeAskPanelText(stdout, stderr, panel)
	}
	if !isTerminal(stderr) {
		fmt.Fprintf(stderr, "peer: ask parent %s; peer result %s\n", parentID, parentID)
	}
	return code
}

func writeAskPanelJSON(stdout, stderr *os.File, panel askPanelOutput) bool {
	data, err := json.MarshalIndent(panel, "", "  ")
	if err != nil {
		reportCLIError(stderr, "result", "could not encode JSON", err)
		return false
	}
	fmt.Fprintln(stdout, string(data))
	return true
}

func writeAskPanelText(stdout, stderr *os.File, panel askPanelOutput) {
	t := panel.Total
	counts := []string{"panel", counted(t.Voices, "voice")}
	state, tone := "done", toneNone
	if t.Failed > 0 {
		counts = append(counts, fmt.Sprintf("%d failed", t.Failed))
	}
	if t.Running > 0 {
		state = fmt.Sprintf("%d running", t.Running)
	} else if t.Answered == 0 && t.Failed > 0 {
		state, tone = "failed", toneFailed
	}
	writeHeader(stdout, counts, state, tone, shortID(panel.ParentEngagementID))
	for _, w := range panel.Warnings {
		writeLabelled(stdout, labelled{label: "warning", text: w})
	}
	for _, v := range panel.Voices {
		fmt.Fprintln(stdout)
		role := ""
		if v.Persona != nil {
			role = *v.Persona
		} else if v.Label != nil {
			role = *v.Label
		}
		text := v.ExternalText
		if v.Result != nil {
			text = v.Result.ResponseText
		}
		seat := v.Seat
		if v.Testimony {
			seat = "file"
		}
		writePanelTurn(stdout, seat, role, v.Status, v.EngagementID, v.Result, text)
		if v.Error != nil {
			fmt.Fprintf(stderr, "peer ask: voice %d (%s): %s\n", v.Voice+1, v.EngagementID, seatText(stderr, v.Error.Message))
		}
	}
	if s := panel.Synthesis; s != nil {
		fmt.Fprintln(stdout)
		var text *string
		if s.Result != nil {
			text = s.Result.ResponseText
		}
		writePanelTurn(stdout, s.Seat, "synthesis", s.Status, s.EngagementID, s.Result, text)
		if s.Error != "" {
			writeLabelled(stdout, labelled{label: "error", text: s.Error})
		}
	}
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "total  "+panelSpend(panel))
	if panel.ParentEngagementID == "" {
		return
	}
	id := hintID(stdout, panel.ParentEngagementID)
	if t.Running > 0 {
		writeLabelled(stdout, labelled{label: "wait", text: "peer wait " + id, command: true}, labelled{label: "read", text: "peer result " + id, command: true})
		return
	}
	writeLabelled(stdout, labelled{label: "again", text: "peer result " + id, command: true})
}

func writePanelTurn(w *os.File, seat, role, status, id string, result *resultjson.Output, text *string) {
	left := []string{seat}
	if role != "" {
		left = append(left, seatText(w, role))
	}
	if result != nil {
		if result.Model.Requested != "" || result.Model.Observed != nil {
			left = append(left, seatText(w, modelField(result.Model)))
		}
		if result.ElapsedMS != nil {
			left = append(left, humanElapsed(time.Duration(*result.ElapsedMS)*time.Millisecond))
		}
	}
	state, tone := "running", toneNone
	if status == string(envelope.StatusSuccess) {
		state = "done"
	} else if status != "running" {
		state, tone = turnState(&envelope.Envelope{Status: envelope.Status(status)}, false)
	}
	writeHeader(w, left, state, tone, shortID(id))
	if text != nil {
		writeRule(w)
		writeAnswer(w, []byte(*text))
		writeRule(w)
	}
	if result == nil {
		return
	}
	var rows []labelled
	if result.Error != nil {
		rows = append(rows, labelled{label: "error", text: result.Error.Code + ": " + result.Error.Message})
	}
	if result.Fence != nil && len(result.Fence.Honor) > 0 {
		rows = append(rows, labelled{label: "not enforced", text: limitNames(result.Fence)})
	}
	for _, warning := range result.Warnings {
		if strings.HasPrefix(warning, resultjson.UnenforcedPrefix) {
			continue
		}
		rows = append(rows, labelled{label: "warning", text: warning})
	}
	writeLabelled(w, rows...)
}

func panelSpend(panel askPanelOutput) string {
	var tokens, charged, list int64
	missing, noun := 0, "voice"
	add := func(result *resultjson.Output) {
		if result == nil || result.Cost.Tokens == nil {
			missing++
			return
		}
		tokens += *result.Cost.Tokens
		if c := result.Cost.ChargedMicros; c != nil && *c > 0 {
			charged += *c
		} else if c := result.Cost.ListEquivalentMicros; c != nil {
			list += *c
		}
	}
	for _, v := range panel.Voices {
		if !v.StillRunning && !v.Testimony {
			add(v.Result)
		}
	}
	if s := panel.Synthesis; s != nil && s.Result != nil {
		before := missing
		if add(s.Result); missing > before {
			noun = "turn"
		}
	}
	parts := []string{groupDigits(tokens) + " tokens"}
	if charged > 0 {
		parts = append(parts, dollars(charged)+" charged")
	}
	if list > 0 {
		parts = append(parts, dollars(list)+" list")
	}
	if missing > 0 {
		parts = append(parts, fmt.Sprintf("%s did not report usage", counted(missing, noun)))
	}
	return strings.Join(parts, "  ")
}
