package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/role"
)

const peerAccessOutputSchemaRef = schemaIDPrefix + "peer-access.v1.json"

var peerAccessTool = tool{
	Name:         "peer_access",
	Title:        "See what an agent may do",
	Description:  "Find out what a job may read, change and reach. action=explain: before you start one, see each value, who decided it, whether this computer enforces it, and if peer would refuse, why and what to do. action=check: check the text of a role file or policy.yaml you drafted; returns every mistake with its fix, what would change, and who may save it. action=audit: the most that past jobs in this project were allowed in any turn, and which could do more than policy.yaml or a role allows. action=settings: every setting, its values and what policy.yaml has now. Calls no model, starts no job and changes no role or policy. When apply.by is \"person\" or a refusal has ask_person, show that to the user; don't do it yourself.",
	Annotations:  map[string]bool{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
	OutputSchema: cliOutputSchema(peerAccessOutputSchemaRef),
	InputSchema: map[string]interface{}{"type": "object", "required": []string{"action"}, "additionalProperties": false, "properties": map[string]interface{}{
		"action":     map[string]interface{}{"type": "string", "enum": []string{"explain", "check", "audit", "settings"}},
		"job":        map[string]interface{}{"type": "string", "enum": []string{"ask", "hire"}, "description": "explain: the kind of job. Default ask."},
		"seat":       map[string]interface{}{"type": "string", "pattern": seatNamePattern, "description": "explain: the agent."},
		"role":       map[string]interface{}{"type": "string", "maxLength": 64, "description": "explain: the role the job would run under."},
		"model":      map[string]interface{}{"type": "string", "minLength": 1, "description": "explain: the model you would pass."},
		"effort":     map[string]interface{}{"type": "string", "minLength": 1, "description": "explain: the effort you would pass."},
		"draft":      map[string]interface{}{"type": "string", "minLength": 1, "maxLength": 32768, "description": "check: the whole text. A role starts with a --- line; anything else is read as policy.yaml."},
		"id":         map[string]interface{}{"type": "string", "description": "audit: one engagement id."},
		"wider_than": map[string]interface{}{"type": "string", "maxLength": 64, "description": "audit: \"policy\" or a role name. Lists only jobs that could do more, and those too old to tell."},
		"limit":      map[string]interface{}{"type": "integer", "minimum": 1, "maximum": 200, "description": "audit: how many jobs, newest first. Default 20."},
	}},
}

type accessToolArgs struct {
	Action    string `json:"action"`
	Job       string `json:"job"`
	Seat      string `json:"seat"`
	Role      string `json:"role"`
	Model     string `json:"model"`
	Effort    string `json:"effort"`
	Draft     string `json:"draft"`
	ID        string `json:"id"`
	WiderThan string `json:"wider_than"`
	Limit     *int   `json:"limit"`
}

func (a accessToolArgs) argv() ([]string, error) {
	belongs := []struct {
		name, action string
		given        bool
	}{
		{"job", "explain", a.Job != ""}, {"seat", "explain", a.Seat != ""}, {"role", "explain", a.Role != ""}, {"model", "explain", a.Model != ""}, {"effort", "explain", a.Effort != ""},
		{"draft", "check", a.Draft != ""}, {"id", "audit", a.ID != ""}, {"wider_than", "audit", a.WiderThan != ""}, {"limit", "audit", a.Limit != nil},
	}
	for _, b := range belongs {
		if b.given && b.action != a.Action {
			return nil, fmt.Errorf("%q goes with action=%s", b.name, b.action)
		}
	}
	for name, word := range map[string]string{"role": a.Role, "wider_than": a.WiderThan} {
		if word != "" && !role.ValidName(word) {
			return nil, fmt.Errorf("%s: %q is not a role name", name, word)
		}
	}
	argv := []string{"access", a.Action, "--json"}
	flag := func(name, value string) {
		if value != "" {
			argv = append(argv, "--"+name+"="+value)
		}
	}
	switch a.Action {
	case "explain":
		if !validAskSeat(a.Seat) {
			return nil, fmt.Errorf("explain needs \"seat\", one of %s", strings.Join(askSeatEnum, ", "))
		}
		if a.Job == "" {
			a.Job = "ask"
		}
		if a.Job != "ask" && a.Job != "hire" {
			return nil, errors.New("job must be ask or hire")
		}
		argv = append(argv, a.Job, a.Seat)
		flag("role", a.Role)
		flag("model", a.Model)
		flag("effort", a.Effort)
	case "check":
		if a.Draft == "" {
			return nil, errors.New("check needs draft, the whole text of a role file or policy.yaml")
		}
		flag("text", a.Draft)
	case "audit":
		if !notFlag(a.ID) {
			return nil, errors.New("id must be an engagement id, not a flag")
		}
		if a.ID != "" {
			argv = append(argv, a.ID)
		}
		flag("wider-than", a.WiderThan)
		if a.Limit != nil {
			flag("limit", strconv.Itoa(*a.Limit))
		}
	case "settings":
	default:
		return nil, errors.New("action must be explain, check, audit or settings")
	}
	return argv, nil
}

func (s *Server) callAccess(ctx context.Context, raw json.RawMessage) *toolResult {
	fail := func(text string) *toolResult { return errorResult(peerAccessTool.Name + ": " + text) }
	var args accessToolArgs
	if err := decodeStrict(raw, &args); err != nil {
		return fail("invalid arguments: " + err.Error())
	}
	argv, err := args.argv()
	if err != nil {
		return fail(err.Error())
	}
	if s.cfg.RunCLI == nil {
		return errorResult("peer: this server cannot run the peer CLI")
	}
	out, diag, err := s.cfg.RunCLI(ctx, argv)
	structured, decodeErr := decodeCLIJSON(out)
	// A refused job and a draft that doesn't load are answers, though they exit 3.
	kind, _ := structured["kind"].(string)
	if decodeErr != nil || !strings.HasPrefix(kind, "access_") {
		return errorResult(cliFailureText(peerAccessTool.Name, argv, structured, diag, firstErr(err, decodeErr, errors.New("no answer"))))
	}
	text, err := json.MarshalIndent(structured, "", "  ")
	if err != nil {
		return fail(err.Error())
	}
	return &toolResult{Content: []contentBlock{{Type: "text", Text: string(text)}}, StructuredContent: structured}
}
