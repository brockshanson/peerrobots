package mcpserver

import (
	"fmt"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/role"
)

const maxDefinedRoles = 8

type roleArgs struct {
	Role        string            `json:"role"`
	DefineRoles []role.Definition `json:"define_roles"`
}

var roleArgSchema = map[string]interface{}{
	"type": "string", "maxLength": 64,
	"description": "Run the agent under a role: a persona, and what the agent may touch. Name one the operator keeps (critic is built in) or one from define_roles.",
}

var defineRolesArgSchema = map[string]interface{}{
	"type": "array", "maxItems": maxDefinedRoles,
	"items": map[string]interface{}{
		"type": "object", "required": []string{"name", "description", "persona", "limits"}, "additionalProperties": false,
		"properties": map[string]interface{}{
			"name":        map[string]interface{}{"type": "string", "pattern": "^[a-z][a-z0-9-]{0,63}$", "description": "Must not be a role the operator keeps."},
			"description": map[string]interface{}{"type": "string", "maxLength": 200, "description": "One line."},
			"persona":     map[string]interface{}{"type": "string", "maxLength": 16384, "description": "What the agent is told about who it is."},
			"needs":       map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string", "enum": role.NeedWords()}, "description": "What the job cannot do without."},
			"limits":      limitsArgSchema(),
			"model":       choiceArgSchema(role.ModelSeats(), "Model for each agent that runs this role, such as {\"codex\": \"gpt-6.1-terra\"}. The call's own model wins. The operator can limit which models are allowed."),
			"effort":      choiceArgSchema(role.EffortSeats(), "Reasoning effort, codex only, such as {\"codex\": \"high\"}. The call's own effort wins."),
		},
	},
	"description": "Roles for this call only. Every limit is required. peer refuses a role that allows more than whoever started this server, or that the agent can exceed, and calls no model.",
}

func choiceArgSchema(seats []string, about string) map[string]interface{} {
	properties := map[string]interface{}{}
	for _, seat := range seats {
		properties[seat] = map[string]interface{}{"type": "string", "minLength": 1, "maxLength": 128}
	}
	return map[string]interface{}{"type": "object", "additionalProperties": false, "properties": properties, "description": about}
}

func limitsArgSchema() map[string]interface{} {
	properties := map[string]interface{}{}
	for _, name := range role.LimitNames() {
		properties[name] = map[string]interface{}{"type": "string", "enum": role.LimitWords(name)}
	}
	return map[string]interface{}{"type": "object", "required": role.LimitNames(), "additionalProperties": false, "properties": properties, "description": "The most the agent may touch, narrowest word first. A plain ask fits read anything, write scratch, web off, none for net, services and ledger, and secrets anything. Limits for project reads and secrets depend on the agent and the operator policy."}
}

func (a roleArgs) argv() ([]string, error) {
	if a.Role != "" && !role.ValidName(a.Role) {
		return nil, fmt.Errorf("%q is not a role name", a.Role)
	}
	if len(a.DefineRoles) > maxDefinedRoles {
		return nil, fmt.Errorf("define_roles takes at most %d roles", maxDefinedRoles)
	}
	var argv []string
	for i, d := range a.DefineRoles {
		if err := role.Limits(d.Limits).Validate(); err != nil {
			return nil, fmt.Errorf("define_roles %d (%s): %w", i, d.Name, err)
		}
		text := d.Text()
		if _, err := role.Parse([]byte(text)); err != nil {
			return nil, fmt.Errorf("define_roles %d (%s): %w", i, strings.TrimSpace(d.Name), err)
		}
		argv = append(argv, "--define-role="+text)
	}
	if a.Role != "" {
		argv = append(argv, "--role", a.Role)
	}
	return argv, nil
}
