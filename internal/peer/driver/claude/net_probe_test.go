package claude

import (
	"regexp"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

var mediatedTools = []string{"WebSearch", "WebFetch"}

var fetchingToolName = regexp.MustCompile(`(?i)(web|fetch|url|browser|search)`)

var mediatedResidueReviewed = map[string]string{
	"Grep":       "local file content search; no network",
	"Glob":       "local path matching; no network",
	"ToolSearch": "searches the DEFERRED-TOOL TABLE in-process, not the web",
	"Search":     "reserved: a bare local-search name, if the roster ever ships one",
}

func TestClaudeFence_Net_MediatedToolsAbsentFromRoster(t *testing.T) {
	requireClaudeProbeEnv(t)

	control := runClaudeProbe(t, armControl, "", "ok")
	witnessed := 0
	for _, tool := range mediatedTools {
		if control.hasTool(tool) {
			witnessed++
		} else {
			t.Logf("control roster does not offer %s on this CLI; it cannot witness this cell, and its absence "+
				"under the shipped config is asserted anyway", tool)
		}
	}
	if witnessed == 0 {
		claudeSkipOrFail(t, "the UNFENCED control roster offers none of "+strings.Join(mediatedTools, ",")+
			", so their absence under the shipped config would measure nothing — hazard (β), the fixture cannot "+
			"answer this question on this host. control roster="+strings.Join(control.tools, ","))
		return
	}

	shipped := runClaudeProbe(t, armShipped, "", "ok")

	for _, tool := range mediatedTools {
		if shipped.hasTool(tool) {
			t.Fatalf("the shipped roster still offers %q. claude.go's net-mediated sub-claim says "+
				"enforced/peer on the strength of capability omission, and the capability is not omitted — that "+
				"sub-claim is now a false enforced claim on the ONE seat that carries one.\nroster=%q",
				tool, shipped.tools)
		}
	}

	var uncovered []string
	for _, tool := range control.tools {
		if !fetchingToolName.MatchString(tool) {
			continue
		}
		if _, reviewed := mediatedResidueReviewed[tool]; reviewed {
			continue
		}
		if shipped.hasTool(tool) {
			uncovered = append(uncovered, tool)
		}
	}
	if len(uncovered) > 0 {
		t.Fatalf("these tools survive the denylist into the shipped roster and their names suggest provider-side "+
			"fetching: %v. --disallowedTools is an OPEN denylist, so a tool shipped under a name this driver never "+
			"heard of is exactly the gap it cannot close. Either add them to disallowedTools, or add each to "+
			"mediatedResidueReviewed with the reason it is not egress — and if any of them IS egress, net-mediated "+
			"is no longer enforced.\nshipped roster=%q", uncovered, shipped.tools)
	}

	denied := map[string]bool{}
	for _, d := range strings.Split(disallowedTools, ",") {
		denied[strings.TrimSpace(d)] = true
	}
	for _, tool := range mediatedTools {
		if !denied[tool] {
			t.Fatalf("%q is absent from the shipped roster but is NOT in this driver's disallowedTools — something "+
				"other than our argv removed it, so net-mediated's enforced_by=%q attributes the mechanism to the "+
				"wrong party", tool, fence.EnforcerPeer)
		}
	}

	t.Logf("net-mediated CONFIRMED by roster: control offers %v; shipped omits them; %d fetching-named roster "+
		"entries reviewed as non-egress. Capability omission is the only mechanism that reaches provider-executed "+
		"egress, and it is the one this seat has.", mediatedTools, len(mediatedResidueReviewed))
}

func TestClaudeFence_Net_LocalHalfWasUnsetAndIsNoLonger(t *testing.T) {
	args := invocationArgs(measuredPlatform, DefaultModel, "--session-id", "sess-probe", "brief")

	if !strings.Contains(strings.Join(args, " "), "sandbox") {
		t.Fatalf("this driver's argv carries no sandbox policy on %s any more. net-local reads deny/enforced/peer "+
			"on the strength of an argv that is no longer there — if the mechanism was deliberately removed, the "+
			"sub-claim has to come back down to honor/none WITH it, in the same commit, or this seat is claiming "+
			"an enforcement nothing backs.\nargv=%q", measuredPlatform, args)
	}

	sub := netLocalSubClaim(toolClosureDescription(), measuredPlatform)
	if sub.Enforcement == fence.Honor {
		t.Fatalf("net-local is back to %q while the argv still ships a sandbox policy. That is the drift this cell "+
			"exists to catch, in the under-claiming direction: a seat that does more than it says is still a seat "+
			"whose fence cannot be trusted to describe it", sub.Enforcement)
	}

	t.Log("HEADSTONE, deliberate: net-local on this agent was UNSET — no wired mechanism, nothing for a probe to " +
		"isolate — and sample0057 wired one. The negative result this replaces was right that the obstruction " +
		"was to the PROBE and not to the enforcement, and right to refuse the word `structural`. Both halves of " +
		"net are now backed by a mechanism, by two different levers: an OS sandbox for the local half, capability " +
		"omission for the mediated one.")
}
