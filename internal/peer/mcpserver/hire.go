package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

const experimentalEnv = "PEER_MCP_EXPERIMENTAL"

const peerHireStartOutputSchemaRef = "https://peerrobots/schemas/peer-hire-start.v1.json"

var hireSeatEnum = seats.Default().HireNames()

var peerHireTool = tool{
	Name:         "peer_hire",
	Title:        "Hire an agent",
	Description:  "Start detached work in the server's configured repository. Each voice gets its own worktree and worker; with more than one, a Claude judge reads their reports and code changes and picks a winner. Creates worktrees, a bead and engagement records, and spends provider quota for every voice. Check progress with peer_status and the plan id. No MCP tool finishes a hire; review and land it in a terminal: " + hireCloseoutSteps + ".",
	Annotations:  map[string]bool{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false, "openWorldHint": true},
	Meta:         map[string]interface{}{"anthropic/requiresUserInteraction": true},
	OutputSchema: cliOutputSchema(peerHireStartOutputSchemaRef),
	InputSchema: map[string]interface{}{"type": "object", "required": []string{"seat", "request"}, "properties": map[string]interface{}{
		"seat":           map[string]interface{}{"type": "string", "pattern": seatNamePattern, "description": "Which agent does the work: " + strings.Join(hireSeatEnum, ", ") + "."},
		"request":        map[string]interface{}{"type": "string", "minLength": 1, "maxLength": 16384, "description": "The brief for the work."},
		"model":          map[string]interface{}{"type": "string", "description": "Model for this hire. Omit it to use the agent's configured default."},
		"effort":         map[string]interface{}{"type": "string", "description": "Reasoning effort, codex only: low, medium, high or xhigh, depending on the model. Omit it to use the configured default. Refused for any other agent."},
		"voices":         map[string]interface{}{"type": "integer", "minimum": 1, "maximum": 4, "description": "Independent voices on the same brief (default 1)."},
		"role":           roleArgSchema,
		"define_roles":   defineRolesArgSchema,
		"parent_bead_id": map[string]interface{}{"type": "string", "description": "Existing bead to file the work under."},
	}, "additionalProperties": false},
}

type hireToolArgs struct {
	Seat   string `json:"seat"`
	Brief  string `json:"request"`
	Model  string `json:"model"`
	Effort string `json:"effort"`
	Voices int    `json:"voices"`
	Parent string `json:"parent_bead_id"`
	roleArgs
}

func (s *Server) experimental() bool {
	return strings.TrimSpace(s.cfg.Getenv(experimentalEnv)) == "1"
}

func (s *Server) hireListed() bool {
	return s.experimental() && s.cfg.HireAvailable != nil && s.cfg.HireAvailable()
}

func (s *Server) hireArgv(raw json.RawMessage) ([]string, error) {
	var a hireToolArgs
	if err := decodeStrict(raw, &a); err != nil {
		return nil, fmt.Errorf("invalid arguments: %v", err)
	}
	a.Seat = seats.Canonical(a.Seat)
	if !validHireSeat(a.Seat) || strings.TrimSpace(a.Brief) == "" || len(a.Brief) > 16384 {
		return nil, errors.New(`requires "seat" (` + strings.Join(hireSeatEnum, " or ") + `) and a non-empty "request" of at most 16 KiB`)
	}
	// peer hire treats a lone dash as a request to read stdin. MCP stdin is
	// protocol framing, never caller content, so it has the same rejection as
	// peer_ask before any CLI or admission work begins.
	if a.Brief == "-" {
		return nil, errors.New(`"request" must not be "-"; send the request text directly`)
	}
	if a.Voices < 0 || a.Voices > 4 || !notFlag(a.Model) || !notFlag(a.Effort) || !notFlag(a.Parent) {
		return nil, errors.New("voices must be 1..4; model, effort and parent_bead_id must not be flags")
	}
	argv := []string{"hire", "--planned", "--json"}
	if a.Voices > 0 {
		argv = append(argv, "--voices", strconv.Itoa(a.Voices))
	}
	if a.Model != "" {
		argv = append(argv, "--model", a.Model)
	}
	if a.Effort != "" {
		argv = append(argv, "--effort", a.Effort)
	}
	if a.Parent != "" {
		argv = append(argv, "--parent", a.Parent)
	}
	roleArgv, err := a.roleArgs.argv()
	if err != nil {
		return nil, err
	}
	return append(append(argv, roleArgv...), a.Seat, "--", a.Brief), nil
}

func validHireSeat(seat string) bool {
	for _, candidate := range hireSeatEnum {
		if seat == candidate {
			return true
		}
	}
	return false
}

func (s *Server) callHire(ctx context.Context, raw json.RawMessage) *toolResult {
	if denied := deniedStartResult(peerHireTool.Name, CLIDir(ctx), nil); denied != nil {
		return denied
	}
	if !s.hireListed() {
		return errorResult("peer_hire: not enabled on this server; it requires PEER_MCP_EXPERIMENTAL=1, a release build, PEER_MCP_HIRE_BASE set to a commit, a beads ledger in the repository and a writable PEERROBOTS_DIR. Nothing was started.")
	}
	argv, err := s.hireArgv(raw)
	if err != nil {
		return errorResult("peer_hire: " + err.Error())
	}
	return s.callCLI(ctx, argv)
}

func hireText(structured map[string]interface{}) string {
	plan, _ := structured["plan_id"].(string)
	outcome, _ := structured["outcome"].(string)
	members, _ := structured["members"].([]interface{})
	spawned := 0
	for _, m := range members {
		if mm, ok := m.(map[string]interface{}); ok && mm["dispatch"] == "spawned" {
			spawned++
		}
	}
	text := fmt.Sprintf("Hire %s: %s, %d of %d voices running.", plan, outcome, spawned, len(members))
	if f, ok := structured["failure"].(map[string]interface{}); ok {
		text += fmt.Sprintf(" Failure: %v (%v).", f["code"], f["precondition"])
	}
	if plan != "" {
		text += " Check it with peer_status id " + plan + "."
	}
	if outcome == "started" {
		steps := hireCloseoutSteps
		if plan != "" {
			steps = strings.ReplaceAll(steps, "<plan id>", plan)
		}
		text += " Review and land it in a terminal: " + steps + "."
	}
	return text
}

const hireCloseoutSteps = "peer hire harvest <plan id> shows each voice, " +
	"peer hire land <plan id> --preview shows what landing would do, " +
	"and peer hire kill <plan id> --remove-worktrees abandons the hire"
