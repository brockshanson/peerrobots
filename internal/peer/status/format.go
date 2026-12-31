package status

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/oneline"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

var dispositionOrder = map[Disposition]int{
	DispositionNeedsYou: 0,
	DispositionStale:    1,
	DispositionActive:   2,
	DispositionRecent:   3,
}

func dispositionRank(d Disposition) int {
	if rank, ok := dispositionOrder[d]; ok {
		return rank
	}
	return len(dispositionOrder)
}

func shortDisplayID(id string) string {
	if strings.HasPrefix(id, "eng_") && len(id) == 30 {
		return id[len(id)-6:]
	}
	return id
}

func inspectCommand(id string) string {
	if shortDisplayID(id) == id {
		return "—"
	}
	return "peer status " + id
}

func writeReadCommands(out *strings.Builder, id string) {
	if shortDisplayID(id) == id {
		return
	}
	fmt.Fprintf(out, "inspect:        peer status %s\n", id)
	fmt.Fprintf(out, "result:         peer result %s\n", id)
}

func writeInspectReference(out *strings.Builder, label, id string) {
	if shortDisplayID(id) == id {
		return
	}
	fmt.Fprintf(out, "%s: peer status %s\n", label, id)
}

// DisplayRows keeps the report in engagement-ID order for JSON and cursors.
// Tied or unknown finish times retain that order within a disposition.
func (report *Report) DisplayRows() []*Snapshot {
	rows := make([]*Snapshot, len(report.Snapshots))
	for i := range report.Snapshots {
		rows[i] = &report.Snapshots[i]
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Disposition != rows[j].Disposition {
			return dispositionRank(rows[i].Disposition) < dispositionRank(rows[j].Disposition)
		}
		return rows[i].FinishedAt.After(rows[j].FinishedAt)
	})
	return rows
}

// FormatTable renders the human-readable listing (`peer status`,
// `peer status --all`) — one line per engagement. The listing stays a
// table: the digest's depth (calls, warnings, assessment) belongs to
// FormatDetail, and a listing that wrapped would be worse at its one job.
// The one digest column here is the active tool, which is the single
// at-a-glance answer to "what is it doing right now".
//
// The disposition column leads state/lease rather than replacing them:
// disposition IS the answer to "which pile is this in" — the same
// deriveDisposition reducer the TUI cockpit groups its shell around —
// but state/lease remain the raw inputs a human reaches for once
// disposition says something needs a look.
func FormatTable(report *Report, verbose ...bool) string {
	showVerbose := formatVerbose(verbose)
	var out strings.Builder
	if report.Unchanged {
		return formatUnchanged(report, showVerbose)
	}
	if len(report.Snapshots) == 0 {
		out.WriteString("peer status: no engagements\n")
	} else {
		rows := report.DisplayRows()
		hasShortID := false
		hasPanel := false
		hasRetireReason := false
		hasAttention := false
		hasOverlap := len(report.PathOverlaps) > 0
		for _, s := range rows {
			if shortDisplayID(s.EngagementID) != s.EngagementID {
				hasShortID = true
			}
			hasPanel = hasPanel || s.PanelID() != ""
			hasRetireReason = hasRetireReason || s.RetireReason != ""
			hasAttention = hasAttention || s.AttentionReason != ""
		}
		tw := tabwriter.NewWriter(&out, 0, 4, 2, ' ', 0)
		fmt.Fprint(tw, "engagement_id\tdisposition\tseat\tverb\tlease\tsummary\tchanged_paths\ttool\tlast_event\tlast_event_age")
		if showVerbose {
			fmt.Fprint(tw, "\tlast_event_at")
		}
		if hasAttention {
			fmt.Fprint(tw, "\tattention")
		}
		if hasOverlap {
			fmt.Fprint(tw, "\toverlap")
		}
		if hasRetireReason {
			fmt.Fprint(tw, "\tretire_reason")
		}
		if hasPanel {
			fmt.Fprint(tw, "\tpanel")
		}
		if hasShortID {
			fmt.Fprint(tw, "\tinspect")
		}
		fmt.Fprintln(tw)
		for _, s := range rows {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s",
				shortDisplayID(s.EngagementID),
				dash(string(s.Disposition)),
				dash(s.SeatLabel()),
				dash(s.Verb),
				dash(string(s.LeaseState)),
				tableSummaryLine(s),
				changedPathCountLabel(s),
				dash(activeToolLabel(s)),
				dash(s.LastEventType),
				dash(relativeAge(s.LastEventAt, report.Freshness.CheckedAt)),
			)
			if showVerbose {
				fmt.Fprintf(tw, "\t%s", dash(s.LastEventAt))
			}
			if hasAttention {
				fmt.Fprintf(tw, "\t%s", dash(attentionLabel(s)))
			}
			if hasOverlap {
				fmt.Fprintf(tw, "\t%s", dash(overlapLabel(s.EngagementID, report.PathOverlaps)))
			}
			if hasRetireReason {
				fmt.Fprintf(tw, "\t%s", dash(s.RetireReason))
			}
			if hasPanel {
				ref := "—"
				if parent := s.PanelID(); parent != "" {
					ref = "peer status " + parent
				}
				fmt.Fprint(tw, "\t"+ref)
			}
			if hasShortID {
				fmt.Fprintf(tw, "\t%s", inspectCommand(s.EngagementID))
			}
			fmt.Fprintln(tw)
		}
		tw.Flush()
	}
	writePathOverlapCompleteness(&out, report)
	writePathOverlapWarnings(&out, report.PathOverlaps)
	if report.EventLogMissing {
		out.WriteString("(no event log; last_event is blank)\n")
	} else if report.EventParseErrors > 0 {
		fmt.Fprintf(&out, "(parse_errors: %d; events may be incomplete)\n", report.EventParseErrors)
	}
	writeHarvestedNote(&out, report)
	writeUnadmittedNote(&out, report)
	writeFreshness(&out, report, showVerbose, false)
	return out.String()
}

func changedPathCountLabel(snapshot *Snapshot) string {
	if snapshot.Verb != "hire" {
		return "—"
	}
	if snapshot.ChangedPaths == nil {
		return "unavailable"
	}
	if len(snapshot.ChangedPaths) == 0 {
		return "none"
	}
	return strconv.Itoa(len(snapshot.ChangedPaths))
}

func overlapLabel(id string, overlaps []PathOverlap) string {
	for _, overlap := range overlaps {
		for _, overlapID := range overlap.EngagementIDs {
			if overlapID == id {
				return "warning"
			}
		}
	}
	return ""
}

func writePathOverlapWarnings(out *strings.Builder, overlaps []PathOverlap) {
	for _, overlap := range overlaps {
		ids := make([]string, 0, len(overlap.EngagementIDs))
		for _, id := range overlap.EngagementIDs {
			ids = append(ids, shortDisplayID(id))
		}
		fmt.Fprintf(out, "warning: overlapping changed path %s (%s)\n", overlap.Path, strings.Join(ids, ", "))
	}
}

func writePathOverlapCompleteness(out *strings.Builder, report *Report) {
	if !report.PathOverlapsIncomplete {
		return
	}
	out.WriteString("warning: overlap check incomplete: some hires could not be read\n")
}

func formatVerbose(verbose []bool) bool {
	return len(verbose) > 0 && verbose[0]
}

func writeHarvestedNote(out *strings.Builder, report *Report) {
	if report.HarvestedHidden == 0 {
		return
	}
	fmt.Fprintf(out, "%d reviewed not shown: peer status --all\n",
		report.HarvestedHidden)
}

func formatUnchanged(report *Report, verbose bool) string {
	var out strings.Builder
	out.WriteString("unchanged:      true (status_version matched --if-version)\n")
	writeFreshness(&out, report, verbose, false)
	return out.String()
}

func writeFreshness(out *strings.Builder, report *Report, verbose, leaseRendered bool) {
	f := report.Freshness
	fmt.Fprintf(out, "status_version: %s\n", report.StatusVersion)
	fmt.Fprintf(out, "checked_at:     %s\n", f.CheckedAt)
	if f.LeaseExpiresAt != "" && !leaseRendered {
		leaseExpiry := f.LeaseExpiresAt
		if !verbose {
			leaseExpiry = relativeDeadline(f.LeaseExpiresAt, f.CheckedAt)
		}
		fmt.Fprintf(out, "lease_expires:  %s (soonest across reported engagements)\n", leaseExpiry)
	}
	if verbose {
		if f.LatestObservationAt != "" {
			fmt.Fprintf(out, "latest_observation: %s\n", f.LatestObservationAt)
		}
		if f.LastActivityAt != "" {
			fmt.Fprintf(out, "last_activity_at: %s\n", f.LastActivityAt)
		}
		if f.LastEffectAt != "" {
			fmt.Fprintf(out, "last_effect_at: %s\n", f.LastEffectAt)
		}
	}
	if f.EffectKnown {
		fmt.Fprintf(out, "diff_shape: +%d/-%d%s\n", f.EffectAdded, f.EffectDeleted, diffShapeScopeNote(f.EffectBasis))
	} else if f.EffectAvailability == "unavailable" {
		fmt.Fprintln(out, "diff_shape: unavailable")
	}
	fmt.Fprintf(out, "next_check_after: %ds\n", f.NextCheckAfterSeconds)
}

func relativeAge(then, now string) string {
	if then == "" || now == "" || then == Unadmitted || now == Unadmitted {
		return ""
	}
	thenTime, thenErr := time.Parse(time.RFC3339Nano, then)
	nowTime, nowErr := time.Parse(time.RFC3339Nano, now)
	if thenErr != nil || nowErr != nil {
		return ""
	}
	if thenTime.After(nowTime) {
		return "clock-skew"
	}
	return compactDuration(nowTime.Sub(thenTime)) + " ago"
}

func relativeDeadline(deadline, now string) string {
	if deadline == "" || now == "" || deadline == Unadmitted || now == Unadmitted {
		return "unknown"
	}
	deadlineTime, deadlineErr := time.Parse(time.RFC3339Nano, deadline)
	nowTime, nowErr := time.Parse(time.RFC3339Nano, now)
	if deadlineErr != nil || nowErr != nil {
		return "unknown"
	}
	if deadlineTime.Before(nowTime) {
		return "overdue by " + compactDuration(nowTime.Sub(deadlineTime))
	}
	return "in " + compactDuration(deadlineTime.Sub(nowTime))
}

func compactDuration(d time.Duration) string {
	if d < time.Minute {
		return strconv.Itoa(int(d.Seconds())) + "s"
	}
	return d.Truncate(time.Second).String()
}

func diffShapeScopeNote(basis string) string {
	switch basis {
	case "base":
		return " (captured work: base ref vs HEAD, plus any uncommitted residue)"
	case "mixed":
		return " (mixed: sums both base-ref and live-HEAD scoped engagements)"
	case "head", "":
		return " (uncommitted residue vs HEAD)"
	default:
		return ""
	}
}

func dash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func providerChildLabel(s *Snapshot) string {
	if !s.ProviderChildKnown {
		return "unknown (cross-host lease)"
	}
	if s.ProviderChildPresent {
		return "present (probed at read time)"
	}
	return "absent"
}

func providerChildPresentString(s *Snapshot) string {
	if s.ProviderPid == nil {
		return ""
	}
	if !s.ProviderChildKnown {
		return "unknown"
	}
	if s.ProviderChildPresent {
		return "present"
	}
	return "absent"
}

func ToolLabel(s *Snapshot) string { return activeToolLabel(s) }

func activeToolLabel(s *Snapshot) string {
	if !s.ActiveToolPresent {
		return ""
	}
	if s.ActiveTool.DurationKnown {
		return toolCallName(s.ActiveTool) + " (" + callDuration(s.ActiveTool) + ")"
	}
	return toolCallName(s.ActiveTool)
}

func summaryLine(s *Snapshot) string {
	fields := []string{"state=" + dash(string(s.State))}
	if s.Outcome != nil {
		outcome := "finished"
		if s.Harvested {
			outcome = "harvested"
		}
		fields = append(fields, "outcome="+outcome)
	}
	if s.ElapsedKnown {
		fields = append(fields, "elapsed="+compactDuration(time.Duration(s.ElapsedSeconds)*time.Second))
	} else {
		fields = append(fields, "elapsed=—")
	}
	if s.EffectKnown {
		fields = append(fields, "diff=+"+strconv.Itoa(s.EffectAdded)+"/-"+strconv.Itoa(s.EffectDeleted))
	} else if s.EffectAvailability == "unavailable" {
		fields = append(fields, "diff=unavailable")
	} else {
		fields = append(fields, "diff=—")
	}
	if s.RunningUsage != nil {
		parts := runningUsageParts(s.RunningUsage)
		if len(parts) > 0 {
			for i, part := range parts {
				if !strings.HasPrefix(part, "credits ") {
					parts[i] = strings.ReplaceAll(part, " ", ",")
				}
			}
			fields = append(fields, "tokens="+strings.Join(parts, ";"))
		} else {
			fields = append(fields, "tokens=—")
		}
	} else {
		fields = append(fields, "tokens=—")
	}
	fields = append(fields, "tool="+dash(activeToolLabel(s)))
	fields = append(fields, "next_action="+dash(s.Recommendation))
	return strings.Join(fields, " ")
}

func tableSummaryLine(s *Snapshot) string {
	copy := *s
	copy.Recommendation = truncateTableAction(copy.Recommendation)
	return strings.NewReplacer(" ", "·", "\t", "·", "\n", "·").Replace(summaryLine(&copy))
}

func truncateTableAction(action string) string {
	const maxRunes = 56
	action = strings.TrimSpace(action)
	runes := []rune(action)
	if len(runes) <= maxRunes {
		return action
	}
	return string(runes[:maxRunes-1]) + "…"
}

func attentionLabel(s *Snapshot) string {
	if s.AttentionReason == "" {
		return ""
	}
	return s.AttentionReason + " (" + strconv.Itoa(s.AttentionElapsedSeconds) + "s)"
}

func writeUnadmittedNote(out *strings.Builder, report *Report) {
	if report.EventFieldsRejected == 0 {
		return
	}
	fmt.Fprintf(out, "(unadmitted: %d event field(s) not shown; peer events has them)\n",
		report.EventFieldsRejected)
}

// FormatDetail renders `peer status <engagement-id>` — one engagement, in
// SBAR order. The order is the point: an agent reading
// this top-to-bottom gets what the engagement IS, then what was OBSERVED,
// then what that adds up to — and a recommendation only if one is
// supported. A detail view that led with a verdict would invite the reader
// to stop before the evidence.
func FormatDetail(report *Report, verbose ...bool) string {
	showVerbose := formatVerbose(verbose)
	if report.Unchanged {
		return formatUnchanged(report, showVerbose)
	}
	var out strings.Builder
	if len(report.Snapshots) == 0 {
		out.WriteString("peer status: no engagement\n")
		writeFreshness(&out, report, showVerbose, false)
		return out.String()
	}
	s := report.Snapshots[0]
	fmt.Fprintf(&out, "summary:        %s\n", summaryLine(&s))
	if s.Verb == "hire" {
		if s.ChangedPaths == nil {
			out.WriteString("changed_paths:  unavailable\n")
		} else if len(s.ChangedPaths) == 0 {
			out.WriteString("changed_paths:  none\n")
		} else {
			for _, changedPath := range s.ChangedPaths {
				fmt.Fprintf(&out, "changed_path:   %s\n", oneline.Text(changedPath.Path))
			}
		}
	}
	writePathOverlapCompleteness(&out, report)
	writePathOverlapWarningsFor(&out, s.EngagementID, report.PathOverlaps)
	if showVerbose && s.DelegationID != "" {
		fmt.Fprintf(&out, "delegation_id:  %s\n", s.DelegationID)
	}
	fmt.Fprintf(&out, "engagement_id:  %s\n", shortDisplayID(s.EngagementID))
	writeReadCommands(&out, s.EngagementID)
	fmt.Fprintf(&out, "name:           %s\n", s.Name)
	fmt.Fprintf(&out, "verb:           %s\n", s.Verb)
	fmt.Fprintf(&out, "seat:           %s\n", s.SeatLabel())
	if parent := s.PanelID(); parent != "" {
		fmt.Fprintf(&out, "panel:          peer status %s\n", parent)
	}
	if showVerbose {
		fmt.Fprintf(&out, "driver_tier:    %s\n", s.DriverTier)
	}
	fmt.Fprintf(&out, "state:          %s\n", s.State)
	if s.RetireReason != "" {
		fmt.Fprintf(&out, "retire_reason:  %s\n", s.RetireReason)
	}
	if s.Harvested {
		fmt.Fprintf(&out, "harvested_at:   %s (reviewed)\n", s.HarvestedAt)
	} else if s.Outcome != nil {
		out.WriteString("outcome:        finished, unreviewed\n")
	}
	fmt.Fprintf(&out, "turns:          %d\n", s.Turns)
	fmt.Fprintf(&out, "lease_state:    %s\n", s.LeaseState)
	if s.LeasePresent {
		if showVerbose {
			fmt.Fprintf(&out, "lease_pid:      %d\n", s.LeasePID)
			fmt.Fprintf(&out, "lease_host:     %s\n", s.LeaseHost)
			fmt.Fprintf(&out, "lease_renewed:  %s (renewal #%d)\n", s.LeaseRenewedAt, s.LeaseRenewalCount)
			fmt.Fprintf(&out, "lease_expires:  %s\n", s.LeaseExpiresAt)
		} else {
			fmt.Fprintf(&out, "lease_expires:  %s\n", relativeDeadline(s.LeaseExpiresAt, report.Freshness.CheckedAt))
		}
	} else {
		out.WriteString("lease:          none\n")
	}
	writeHireParentDetail(&out, s.HireParent)
	if s.ProviderPid != nil {
		if showVerbose {
			fmt.Fprintf(&out, "provider_pid:   %d\n", *s.ProviderPid)
		}
		fmt.Fprintf(&out, "provider_child: %s\n", providerChildLabel(&s))
		if s.ProviderChildSeenAt != "" && showVerbose {
			fmt.Fprintf(&out, "child_seen_at:  %s (as of renewal #%d)\n", s.ProviderChildSeenAt, s.LeaseRenewalCount)
		}
	}
	if s.ProviderStartedAt != "" && showVerbose {
		fmt.Fprintf(&out, "provider_started: %s\n", s.ProviderStartedAt)
	}
	if s.FirstOutputAt != "" && showVerbose {
		fmt.Fprintf(&out, "first_output:    %s\n", s.FirstOutputAt)
	}
	if s.AttentionReason != "" {
		fmt.Fprintf(&out, "attention:       %s\n", attentionLabel(&s))
	}

	if showVerbose {
		fmt.Fprintf(&out, "last_event:     %s at %s\n", dash(s.LastEventType), dash(s.LastEventAt))
	} else {
		fmt.Fprintf(&out, "last_event:     %s\n", dash(s.LastEventType))
		if s.LastEventType != "" {
			fmt.Fprintf(&out, "last_event_age: %s\n", dash(relativeAge(s.LastEventAt, report.Freshness.CheckedAt)))
		}
	}
	if s.SecondsSinceLastEventKnown {
		fmt.Fprintf(&out, "event_silence:  %ds since the last decoded event\n", s.SecondsSinceLastEvent)
	}
	fmt.Fprintf(&out, "events_seen:    %d\n", s.DecodedEventCount)
	if s.Outcome != nil {
		o := s.Outcome
		fmt.Fprintf(&out, "capture_sha:    %s\n", dash(o.CaptureSHA))
		fmt.Fprintf(&out, "artifact_path:  %s\n", o.ArtifactPath)
		if o.DiffEmptyKnown {
			fmt.Fprintf(&out, "diff_empty:     %v\n", o.DiffEmpty)
		}
		if o.ModelObserved != "" {
			fmt.Fprintf(&out, "model_observed: %s\n", o.ModelObserved)
		}
	}
	if s.RunningUsage != nil {
		u := s.RunningUsage
		label := "as reported by the agent"
		if u.Source != "" {
			label += ", source " + u.Source
		}
		parts := runningUsageParts(u)
		if len(parts) > 0 {
			fmt.Fprintf(&out, "tokens_running: %s (%s, running total)\n", strings.Join(parts, "; "), label)
		}
		if u.AsOf != "" {
			fmt.Fprintf(&out, "tokens_as_of:   %s\n", u.AsOf)
		}
		if u.Quota != nil && u.Quota.UsedPercent != nil {
			fmt.Fprintf(&out, "quota_used:     %.1f%%\n", *u.Quota.UsedPercent)
		}
	}
	if s.ActiveToolPresent {
		if showVerbose {
			fmt.Fprintf(&out, "active_tool:    %s (started %s, outcome %s)\n",
				activeToolLabel(&s), dash(s.ActiveTool.StartedAt), s.ActiveTool.Outcome)
		} else {
			fmt.Fprintf(&out, "active_tool:    %s (outcome %s)\n", activeToolLabel(&s), s.ActiveTool.Outcome)
		}
	}
	for _, c := range s.RecentCalls {
		dur := "duration unknown"
		if c.DurationKnown {
			dur = callDuration(c)
		}
		fmt.Fprintf(&out, "call:           %s (%s, outcome %s)\n", toolCallName(c), dur, c.Outcome)
	}
	for _, w := range s.Warnings {
		fmt.Fprintf(&out, "warning:        %s %s at %s\n", w.EventType, dash(w.Observation), dash(w.At))
	}
	for _, observation := range s.RepeatedToolTargets {
		fmt.Fprintf(&out, "observation:    %s\n", observation.Evidence)
	}
	if s.CursorApplied {
		fmt.Fprintf(&out, "new_events:     %d since the supplied cursor\n", s.NewSinceCursor)
	}
	if s.Cursor != "" && showVerbose {
		fmt.Fprintf(&out, "cursor:         %s\n", s.Cursor)
	}
	if s.Assessment != "" {
		fmt.Fprintf(&out, "assessment:     %s\n", s.Assessment)
	}
	if s.Recommendation != "" {
		fmt.Fprintf(&out, "recommendation: %s\n", s.Recommendation)
	}

	if report.EventLogMissing {
		out.WriteString("(no event log)\n")
	} else if report.EventParseErrors > 0 {
		fmt.Fprintf(&out, "(parse_errors: %d; events may be incomplete)\n", report.EventParseErrors)
	}
	writeUnadmittedNote(&out, report)
	writeFreshness(&out, report, showVerbose, s.LeasePresent)
	return out.String()
}

func runningUsageParts(u *RunningUsage) []string {
	if u == nil {
		return nil
	}
	tokens := []string{}
	if u.tokensInSet {
		tokens = append(tokens, fmt.Sprintf("in=%d", u.TokensIn))
	}
	if u.tokensOutSet {
		tokens = append(tokens, fmt.Sprintf("out=%d", u.TokensOut))
	}
	if u.thinkingTokensSet {
		tokens = append(tokens, fmt.Sprintf("thinking=%d", u.ThinkingTokens))
	}
	if u.cacheReadTokensSet {
		tokens = append(tokens, fmt.Sprintf("cache_read=%d", u.CacheReadTokens))
	}
	if u.CacheWriteTokens != nil {
		tokens = append(tokens, fmt.Sprintf("cache_write=%d", *u.CacheWriteTokens))
	}
	parts := []string{}
	if len(tokens) > 0 {
		parts = append(parts, strings.Join(tokens, " "))
	}
	credits := []string{}
	if u.NanoAIU != nil {
		credits = append(credits, fmt.Sprintf("nano_aiu=%d", *u.NanoAIU))
	}
	if u.PremiumRequests != nil {
		credits = append(credits, fmt.Sprintf("premium_requests=%d", *u.PremiumRequests))
	}
	if len(credits) > 0 {
		parts = append(parts, "credits "+strings.Join(credits, " "))
	}
	return parts
}

func writePathOverlapWarningsFor(out *strings.Builder, id string, overlaps []PathOverlap) {
	for _, overlap := range overlaps {
		containsID := false
		otherIDs := make([]string, 0, len(overlap.EngagementIDs))
		for _, overlapID := range overlap.EngagementIDs {
			if overlapID == id {
				containsID = true
				continue
			}
			otherIDs = append(otherIDs, shortDisplayID(overlapID))
		}
		if containsID && len(otherIDs) > 0 {
			fmt.Fprintf(out, "warning:        changed path overlaps %s with %s\n", oneline.Text(overlap.Path), strings.Join(otherIDs, ", "))
		}
	}
}

type jsonSnapshot struct {
	EngagementID  string         `json:"engagement_id"`
	DelegationID  string         `json:"delegation_id,omitempty"`
	Name          string         `json:"name"`
	Verb          string         `json:"verb"`
	Seat          string         `json:"seat"`
	DriverTier    string         `json:"driver_tier"`
	State         string         `json:"state"`
	Turns         int            `json:"turns"`
	CreatedAt     string         `json:"created_at,omitempty"`
	RetireReason  string         `json:"retire_reason,omitempty"`
	LeaseState    string         `json:"lease_state"`
	Lease         *jsonLease     `json:"lease"`
	Admission     *jsonAdmission `json:"admission,omitempty"`
	HireAdmission *HireAdmission `json:"hire_admission,omitempty"`

	HireParent *jsonHireParent `json:"hire_parent,omitempty"`
	Panel      *jsonPanel      `json:"panel,omitempty"`
	Timing     *jsonTiming     `json:"timing,omitempty"`

	FailureReason string `json:"failure_reason,omitempty"`

	Judge *JudgeState `json:"judge,omitempty"`

	Disposition string `json:"disposition"`

	HarvestedAt string `json:"harvested_at,omitempty"`

	ElapsedSeconds        *int `json:"elapsed_seconds,omitempty"`
	DecodedEventCount     int  `json:"decoded_event_count"`
	SecondsSinceLastEvent *int `json:"seconds_since_last_event,omitempty"`

	LastEventType string            `json:"last_event_type,omitempty"`
	LastEventAt   string            `json:"last_event_at,omitempty"`
	ChangedPaths  []jsonChangedPath `json:"changed_paths"`

	ActiveTool          *jsonCall                   `json:"active_tool,omitempty"`
	RecentCalls         []jsonCall                  `json:"recent_calls,omitempty"`
	RunningUsage        *RunningUsage               `json:"running_usage,omitempty"`
	Outcome             *jsonOutcome                `json:"outcome,omitempty"`
	Warnings            []jsonWarn                  `json:"warnings,omitempty"`
	RepeatedToolTargets []jsonToolTargetObservation `json:"repeated_identical_tool_targets,omitempty"`

	Cursor         string `json:"cursor,omitempty"`
	NewSinceCursor *int   `json:"new_since_cursor,omitempty"`

	Assessment     string `json:"assessment,omitempty"`
	Recommendation string `json:"recommendation,omitempty"`

	AttentionReason         string `json:"attention_reason,omitempty"`
	AttentionElapsedSeconds *int   `json:"attention_elapsed_seconds,omitempty"`

	ProviderChildPresent string `json:"provider_child_present,omitempty"`
}

type jsonAdmission struct {
	PlanID       string `json:"plan_id"`
	Role         string `json:"role"`
	MemberIndex  *int   `json:"member_index"`
	ChargedUnits int    `json:"charged_units"`
	GrantVersion int    `json:"grant_version"`
}

func jsonAdmissionOf(a *Admission) *jsonAdmission {
	if a == nil {
		return nil
	}
	return &jsonAdmission{
		PlanID:       a.PlanID,
		Role:         a.Role,
		MemberIndex:  a.MemberIndex,
		ChargedUnits: a.ChargedUnits,
		GrantVersion: a.GrantVersion,
	}
}

type jsonLease struct {
	Pid            int    `json:"pid"`
	Host           string `json:"host"`
	RenewedAt      string `json:"renewed_at"`
	LeaseExpiresAt string `json:"lease_expires_at"`
	RenewalCount   int    `json:"renewal_count"`

	ProviderPid         *int   `json:"provider_pid,omitempty"`
	ProviderStartedAt   string `json:"provider_started_at,omitempty"`
	ProviderChildSeenAt string `json:"provider_child_seen_at,omitempty"`
	FirstOutputAt       string `json:"first_output_at,omitempty"`
}

type jsonHireParent struct {
	Voices int `json:"voices"`
	// VoiceEngagementIDs is []jsonVoiceEngagementID, not []string, for the
	// same rejectLooseTypes reason as HireParent.VoiceEngagementIDs
	// (hire_parent.go) — jsonVoiceEngagementID's own MarshalJSON collapses
	// it back to a bare string on the wire, so the JSON shape is
	// unaffected: `"voice_engagement_ids": ["eng_v1", ...]`, never an
	// array of objects.
	VoiceEngagementIDs []jsonVoiceEngagementID `json:"voice_engagement_ids"`
	GateClaimedBy      *string                 `json:"gate_claimed_by"`
	GateClaimedAt      string                  `json:"gate_claimed_at,omitempty"`
	WinnerEngagementID *string                 `json:"winner_engagement_id"`
	GateSource         string                  `json:"gate_source,omitempty"`
	Stuck              bool                    `json:"stuck"`
	StuckReason        string                  `json:"stuck_reason,omitempty"`
	VoiceDetail        []jsonHireVoiceDetail   `json:"voice_detail"`
}

type jsonHireVoiceDetail struct {
	EngagementID  string      `json:"engagement_id"`
	Seat          string      `json:"seat"`
	State         string      `json:"state"`
	Terminal      bool        `json:"terminal"`
	Branch        string      `json:"branch"`
	LeaseState    *string     `json:"lease_state"`
	PID           *int        `json:"pid"`
	HasOutput     bool        `json:"has_output"`
	FailureReason *string     `json:"failure_reason"`
	AgeSeconds    int         `json:"age_seconds"`
	Timing        *jsonTiming `json:"timing,omitempty"`
}

func writeHireParentDetail(out *strings.Builder, hp *HireParent) {
	if hp == nil {
		return
	}
	fmt.Fprintf(out, "hire_parent:    %d voice(s), winner=%s, gate_claimed_by=%s\n",
		hp.Voices, dash(shortDisplayID(hp.WinnerEngagementID)), dash(shortDisplayID(hp.GateClaimedBy)))
	writeInspectReference(out, "winner inspect", hp.WinnerEngagementID)
	writeInspectReference(out, "gate inspect", hp.GateClaimedBy)
	if hp.Stuck {
		fmt.Fprintf(out, "stuck:          %s\n", hp.StuckReason)
	}
	for _, vd := range hp.VoiceDetail {
		line := fmt.Sprintf("voice %s: %s, %s, %ds", shortDisplayID(vd.EngagementID), vd.State, hireVoiceDescriptor(vd), vd.AgeSeconds)
		if hp.Stuck && vd.EngagementID == hp.StuckVoiceID {
			line += " (STUCK)"
		}
		fmt.Fprintln(out, line)
		writeInspectReference(out, "voice inspect", vd.EngagementID)
	}
	fmt.Fprintln(out, "why a voice failed: peer events <voice-id>")
}

func hireVoiceDescriptor(vd HireVoiceDetail) string {
	if vd.Terminal {
		return "terminal"
	}
	switch vd.LeaseState {
	case "never_started":
		return "no process ever spawned"
	case string(supervisor.StateAbandoned):
		return "lease expired, no live process"
	case "":
		return "no lease evidence"
	default:
		return "lease " + vd.LeaseState
	}
}

type jsonVoiceEngagementID struct {
	EngagementID string
}

func (v jsonVoiceEngagementID) MarshalJSON() ([]byte, error) {
	return json.Marshal(v.EngagementID)
}

func jsonHireParentOf(hp *HireParent) *jsonHireParent {
	if hp == nil {
		return nil
	}
	out := &jsonHireParent{
		VoiceEngagementIDs: []jsonVoiceEngagementID{},
		VoiceDetail:        []jsonHireVoiceDetail{},
		Voices:             hp.Voices,
		GateClaimedAt:      hp.GateClaimedAt,
		GateSource:         hp.GateSource,
		Stuck:              hp.Stuck,
		StuckReason:        hp.StuckReason,
	}
	for _, id := range hp.VoiceEngagementIDs {
		out.VoiceEngagementIDs = append(out.VoiceEngagementIDs, jsonVoiceEngagementID{EngagementID: id.EngagementID})
	}
	if hp.GateClaimedBy != "" {
		v := hp.GateClaimedBy
		out.GateClaimedBy = &v
	}
	if hp.WinnerEngagementID != "" {
		v := hp.WinnerEngagementID
		out.WinnerEngagementID = &v
	}
	for _, vd := range hp.VoiceDetail {
		jvd := jsonHireVoiceDetail{
			EngagementID: vd.EngagementID,
			Seat:         vd.Seat,
			Timing:       jsonTimingOf(vd.Timing),
			State:        string(vd.State),
			Terminal:     vd.Terminal,
			Branch:       vd.Branch,
			HasOutput:    vd.HasOutput,
			AgeSeconds:   vd.AgeSeconds,
		}
		if vd.LeaseStateKnown {
			ls := vd.LeaseState
			jvd.LeaseState = &ls
		}
		if vd.PIDKnown {
			p := vd.PID
			jvd.PID = &p
		}
		if vd.FailureReason != "" {
			fr := vd.FailureReason
			jvd.FailureReason = &fr
		}
		out.VoiceDetail = append(out.VoiceDetail, jvd)
	}
	return out
}

type jsonOutcome struct {
	DiffEmpty     *bool           `json:"diff_empty,omitempty"`
	CaptureSHA    string          `json:"capture_sha,omitempty"`
	ArtifactPath  string          `json:"artifact_path"`
	Usage         *envelope.Usage `json:"usage,omitempty"`
	ModelObserved string          `json:"model_observed,omitempty"`
}

func jsonOutcomeOf(o *Outcome) *jsonOutcome {
	if o == nil {
		return nil
	}
	out := &jsonOutcome{
		CaptureSHA:    o.CaptureSHA,
		ArtifactPath:  o.ArtifactPath,
		Usage:         o.Usage,
		ModelObserved: o.ModelObserved,
	}
	if o.DiffEmptyKnown {
		v := o.DiffEmpty
		out.DiffEmpty = &v
	}
	return out
}

type jsonCall struct {
	Name                 string `json:"name"`
	StartedAt            string `json:"started_at,omitempty"`
	CompletedAt          string `json:"completed_at,omitempty"`
	DurationSeconds      *int   `json:"duration_seconds,omitempty"`
	DurationMilliseconds *int64 `json:"duration_milliseconds,omitempty"`
	CommandBinary        string `json:"command_binary,omitempty"`
	ArgumentCount        *int   `json:"argument_count,omitempty"`
	TargetPath           string `json:"target_path,omitempty"`
	Outcome              string `json:"outcome"`
}

type jsonWarn struct {
	EventType   string `json:"event_type"`
	Observation string `json:"observation,omitempty"`
	At          string `json:"at,omitempty"`
}

type jsonToolTargetObservation struct {
	Evidence string `json:"evidence"`
}

type jsonChangedPath struct {
	Path string
}

func (p jsonChangedPath) MarshalJSON() ([]byte, error) {
	return json.Marshal(p.Path)
}

func jsonChangedPaths(paths []ChangedPath) []jsonChangedPath {
	if paths == nil {
		return nil
	}
	out := make([]jsonChangedPath, 0, len(paths))
	for _, changedPath := range paths {
		out = append(out, jsonChangedPath{Path: changedPath.Path})
	}
	return out
}

type jsonReport struct {
	Rows                []jsonSnapshot `json:"rows"`
	EventParseErrors    int            `json:"event_parse_errors"`
	EventLogMissing     bool           `json:"event_log_missing"`
	EventFieldsRejected int            `json:"event_fields_rejected"`

	HarvestedHidden int `json:"harvested_hidden"`

	HiddenCount *jsonHidden `json:"hidden_count,omitempty"`
	Hint        string      `json:"hint,omitempty"`
	StateFresh  bool        `json:"state_fresh,omitempty"`

	StatusVersion        string                  `json:"status_version"`
	Unchanged            bool                    `json:"unchanged,omitempty"`
	TotalRows            *int                    `json:"total_rows,omitempty"`
	NextCursor           string                  `json:"next_cursor,omitempty"`
	Freshness            jsonFreshness           `json:"freshness"`
	PathOverlaps         []jsonPathOverlap       `json:"path_overlaps"`
	PathOverlapsComplete bool                    `json:"path_overlaps_complete"`
	Wait                 *resultjson.WaitOutcome `json:"wait,omitempty"`
}

type jsonPathOverlap struct {
	Path          string   `json:"path"`
	EngagementIDs []string `json:"engagement_ids"`
}

type jsonHidden struct {
	Total        int `json:"total"`
	Idle         int `json:"idle"`
	Retired      int `json:"retired"`
	Acknowledged int `json:"acknowledged"`
}

func statusHint(report *Report) (*jsonHidden, string) {
	h := jsonHidden{Idle: report.HiddenIdle, Retired: report.HiddenRetired, Acknowledged: report.HarvestedHidden}
	h.Total = h.Idle + h.Retired + h.Acknowledged
	if h.Total > 0 {
		return &h, fmt.Sprintf("%d finished engagement(s) hidden by the default listing (idle %d, retired %d, acknowledged %d). Pass all=true (CLI: peer status --all) to list them, or read an answer with peer_result id <id> (CLI: peer result <id>).",
			h.Total, h.Idle, h.Retired, h.Acknowledged)
	}
	if report.StateFresh {
		return nil, "No engagements yet in this state directory; event_log_missing only means nothing has run. Start one with peer_ask (CLI: peer ask)."
	}
	return nil, ""
}

type jsonFreshness struct {
	LastActivityAt        string `json:"last_activity_at,omitempty"`
	LastEffectAt          string `json:"last_effect_at,omitempty"`
	EffectAvailability    string `json:"effect_availability,omitempty"`
	DiffAdded             *int   `json:"diff_added,omitempty"`
	DiffDeleted           *int   `json:"diff_deleted,omitempty"`
	DiffBasis             string `json:"diff_basis,omitempty"`
	CheckedAt             string `json:"checked_at"`
	LeaseExpiresAt        string `json:"lease_expires_at,omitempty"`
	LatestObservationAt   string `json:"latest_observation_at,omitempty"`
	NextCheckAfterSeconds int    `json:"next_check_after_seconds"`
}

func jsonCallOf(c ToolCall) jsonCall {
	out := jsonCall{
		Name:          toolActivityFact(c.CommandBinary, c.ArgumentCount, c.TargetPath),
		StartedAt:     c.StartedAt,
		CompletedAt:   c.CompletedAt,
		Outcome:       c.Outcome,
		CommandBinary: c.CommandBinary,
		ArgumentCount: c.ArgumentCount,
		TargetPath:    c.TargetPath,
	}
	if c.DurationKnown {
		d := c.DurationSeconds
		out.DurationSeconds = &d
		ms := c.DurationMilliseconds
		out.DurationMilliseconds = &ms
	}
	return out
}

// FormatJSON renders `peer status --json` / `peer status <id> --json`.
func FormatJSON(report *Report) (string, error) {
	out := jsonReport{
		Rows:                []jsonSnapshot{},
		EventParseErrors:    report.EventParseErrors,
		EventLogMissing:     report.EventLogMissing,
		EventFieldsRejected: report.EventFieldsRejected,
		HarvestedHidden:     report.HarvestedHidden,
		StateFresh:          report.StateFresh,
		StatusVersion:       report.StatusVersion,
		Unchanged:           report.Unchanged,
		TotalRows:           report.TotalRows,
		NextCursor:          report.NextCursor,
		Freshness: jsonFreshness{
			LastActivityAt:        report.Freshness.LastActivityAt,
			LastEffectAt:          report.Freshness.LastEffectAt,
			EffectAvailability:    report.Freshness.EffectAvailability,
			CheckedAt:             report.Freshness.CheckedAt,
			LeaseExpiresAt:        report.Freshness.LeaseExpiresAt,
			LatestObservationAt:   report.Freshness.LatestObservationAt,
			NextCheckAfterSeconds: report.Freshness.NextCheckAfterSeconds,
		},
		PathOverlaps:         []jsonPathOverlap{},
		PathOverlapsComplete: !report.PathOverlapsIncomplete,
	}
	if report.Freshness.EffectKnown {
		a, d := report.Freshness.EffectAdded, report.Freshness.EffectDeleted
		out.Freshness.DiffAdded = &a
		out.Freshness.DiffDeleted = &d
		out.Freshness.DiffBasis = report.Freshness.EffectBasis
	}
	out.Wait = report.Wait
	for _, s := range report.Snapshots {
		js := jsonSnapshot{
			HireAdmission:        s.HireAdmission,
			EngagementID:         s.EngagementID,
			DelegationID:         s.DelegationID,
			Name:                 s.Name,
			Verb:                 s.Verb,
			Seat:                 s.Seat,
			DriverTier:           s.DriverTier,
			State:                string(s.State),
			Turns:                s.Turns,
			CreatedAt:            s.CreatedAt,
			RetireReason:         s.RetireReason,
			LeaseState:           string(s.LeaseState),
			Admission:            jsonAdmissionOf(s.Admission),
			Disposition:          string(s.Disposition),
			HarvestedAt:          s.HarvestedAt,
			DecodedEventCount:    s.DecodedEventCount,
			LastEventType:        s.LastEventType,
			LastEventAt:          s.LastEventAt,
			ChangedPaths:         jsonChangedPaths(s.ChangedPaths),
			Cursor:               s.Cursor,
			Assessment:           s.Assessment,
			Recommendation:       s.Recommendation,
			AttentionReason:      s.AttentionReason,
			ProviderChildPresent: providerChildPresentString(&s),
			HireParent:           jsonHireParentOf(s.HireParent),
			Panel:                jsonPanelOf(s.Panel),
			Timing:               jsonTimingOf(s.Timing),
			FailureReason:        s.FailureReason,
			Judge:                s.Judge,
			RunningUsage:         s.RunningUsage,
			Outcome:              jsonOutcomeOf(s.Outcome),
		}
		if s.LeasePresent {
			js.Lease = &jsonLease{
				Pid:            s.LeasePID,
				Host:           s.LeaseHost,
				RenewedAt:      s.LeaseRenewedAt,
				LeaseExpiresAt: s.LeaseExpiresAt,
				RenewalCount:   s.LeaseRenewalCount,
			}
			if s.ProviderPid != nil {
				pid := *s.ProviderPid
				js.Lease.ProviderPid = &pid
				js.Lease.ProviderChildSeenAt = s.ProviderChildSeenAt
			}
			js.Lease.ProviderStartedAt = s.ProviderStartedAt
			js.Lease.FirstOutputAt = s.FirstOutputAt
		}
		if s.AttentionReason != "" {
			v := s.AttentionElapsedSeconds
			js.AttentionElapsedSeconds = &v
		}
		if s.ElapsedKnown {
			v := s.ElapsedSeconds
			js.ElapsedSeconds = &v
		}
		if s.SecondsSinceLastEventKnown {
			v := s.SecondsSinceLastEvent
			js.SecondsSinceLastEvent = &v
		}
		if s.ActiveToolPresent {
			c := jsonCallOf(s.ActiveTool)
			js.ActiveTool = &c
		}
		for _, c := range s.RecentCalls {
			js.RecentCalls = append(js.RecentCalls, jsonCallOf(c))
		}
		for _, w := range s.Warnings {
			js.Warnings = append(js.Warnings, jsonWarn{EventType: w.EventType, Observation: w.Observation, At: w.At})
		}
		for _, observation := range s.RepeatedToolTargets {
			js.RepeatedToolTargets = append(js.RepeatedToolTargets, jsonToolTargetObservation{Evidence: observation.Evidence})
		}
		if s.CursorApplied {
			v := s.NewSinceCursor
			js.NewSinceCursor = &v
		}
		out.Rows = append(out.Rows, js)
	}
	for _, overlap := range report.PathOverlaps {
		out.PathOverlaps = append(out.PathOverlaps, jsonPathOverlap{Path: overlap.Path, EngagementIDs: overlap.EngagementIDs})
	}
	out.HiddenCount, out.Hint = statusHint(report)
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return "", fmt.Errorf("status: marshal json: %w", err)
	}
	return string(data) + "\n", nil
}

func toolCallName(c ToolCall) string {
	return toolActivityFact(c.CommandBinary, c.ArgumentCount, c.TargetPath)
}

func callDuration(c ToolCall) string {
	ms := c.DurationMilliseconds
	if ms == 0 && c.DurationSeconds != 0 {
		ms = int64(c.DurationSeconds) * 1000
	}
	if ms%1000 == 0 {
		return strconv.FormatInt(ms/1000, 10) + "s"
	}
	return strconv.FormatFloat(float64(ms)/1000, 'f', 3, 64) + "s"
}
