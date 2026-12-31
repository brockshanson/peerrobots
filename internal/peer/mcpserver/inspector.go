package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
	"github.com/peerrobots/peerrobots/internal/peer/mcpinspector"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

var peerInspectTool = tool{
	Name:         "peer_inspect",
	Title:        "Inspect a peer engagement",
	Description:  "Show one engagement and its voices without changing them. Returns its status object; hosts with MCP Apps can open a read-only inspector on it.",
	Annotations:  map[string]bool{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
	OutputSchema: cliOutputSchema(peerStatusOutputSchemaRef),
	InputSchema: map[string]interface{}{"type": "object", "required": []string{"id"}, "properties": map[string]interface{}{
		"id": map[string]interface{}{"type": "string", "description": "Exact engagement id."},
	}, "additionalProperties": false},
}

var peerInspectorReadTool = tool{
	Name:         "peer_inspector_read",
	Title:        "Read peer inspector data",
	Description:  "Read-only inspector callback: the peer status --json object for an exact engagement, or one digest-pinned peer result --json page. Never starts work or acknowledges.",
	Annotations:  map[string]bool{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
	OutputSchema: cliOutputSchema(peerStatusOutputSchemaRef, peerResultOutputSchemaRef),
	InputSchema: map[string]interface{}{"type": "object", "required": []string{"operation", "id"}, "properties": map[string]interface{}{
		"operation":       map[string]interface{}{"type": "string", "enum": []string{"status", "result"}},
		"id":              map[string]interface{}{"type": "string"},
		"turn":            map[string]interface{}{"type": "integer", "minimum": 1},
		"offset":          map[string]interface{}{"type": "integer", "minimum": 0},
		"max_bytes":       map[string]interface{}{"type": "integer", "minimum": 1, "maximum": resultread.MaxPageBytes},
		"expected_sha256": map[string]interface{}{"type": "string", "pattern": hashutil.SHA256HexPattern},
	}, "additionalProperties": false},
}

func uiCapability(raw json.RawMessage) bool {
	var caps struct {
		Extensions map[string]json.RawMessage `json:"extensions"`
	}
	if json.Unmarshal(raw, &caps) != nil {
		return false
	}
	var ui struct {
		MIMETypes []string `json:"mimeTypes"`
	}
	if json.Unmarshal(caps.Extensions[mcpinspector.Extension], &ui) != nil {
		return false
	}
	for _, m := range ui.MIMETypes {
		if m == mcpinspector.MIMEType {
			return true
		}
	}
	return false
}

// appsNegotiated reads the Apps capability for this request: from the
// legacy initialize handshake, or from a modern request's own _meta.
func (s *Server) appsNegotiated(params json.RawMessage, era requestEra) bool {
	if !s.experimental() {
		return false
	}
	if era != eraModern {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.legacyApps
	}
	var p struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	if json.Unmarshal(params, &p) != nil {
		return false
	}
	return uiCapability(p.Meta[metaClientCapabilities])
}

func (s *Server) noteLegacyApps(params json.RawMessage) {
	var p struct {
		Capabilities json.RawMessage `json:"capabilities"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	s.mu.Lock()
	s.legacyApps = uiCapability(p.Capabilities)
	s.mu.Unlock()
}

func (s *Server) serverCapabilities() map[string]interface{} {
	caps := map[string]interface{}{"tools": map[string]interface{}{}, "resources": map[string]interface{}{}, "prompts": map[string]interface{}{}, "completions": map[string]interface{}{}}
	if s.experimental() {
		caps["extensions"] = map[string]interface{}{mcpinspector.Extension: map[string]interface{}{}}
	}
	return caps
}

func inspectorToolDefinitions() []tool {
	inspect := peerInspectTool
	inspect.Meta = map[string]interface{}{"ui": map[string]interface{}{"resourceUri": mcpinspector.ResourceURI, "visibility": []string{"model"}}}
	reader := peerInspectorReadTool
	reader.Meta = map[string]interface{}{"ui": map[string]interface{}{"visibility": []string{"app"}}}
	return []tool{inspect, reader}
}

func (s *Server) inspectorTools(apps bool) []tool {
	if !s.experimental() {
		return nil
	}
	defs := inspectorToolDefinitions()
	if !apps {
		inspect := defs[0]
		inspect.Meta = nil
		return []tool{inspect}
	}
	return defs
}

func (s *Server) callInspect(ctx context.Context, raw json.RawMessage) *toolResult {
	if !s.experimental() {
		return errorResult("peer_inspect: not enabled on this server; it requires PEER_MCP_EXPERIMENTAL=1")
	}
	var a struct {
		ID string `json:"id"`
	}
	if err := decodeStrict(raw, &a); err != nil {
		return errorResult(fmt.Sprintf("peer_inspect: invalid arguments: %v", err))
	}
	if !resultread.ValidID(a.ID) {
		return errorResult("peer_inspect: requires one exact engagement id")
	}
	dir, err := s.resolveProjectForID(a.ID)
	if err != nil {
		return errorResult("peer_inspect: " + err.Error())
	}
	r := s.callCLI(withCLIDir(ctx, dir), []string{"status", "--json", a.ID})
	if !r.IsError {
		label := "Peer engagement "
		hint := ""
		if data, ok := r.StructuredContent.(map[string]any); ok {
			row := statusRowForID(data, a.ID)
			if row["panel"] != nil {
				label = "Peer panel "
			}
			if admission, ok := row["admission"].(map[string]any); ok && admission["role"] == "child" {
				if parent, _ := admission["plan_id"].(string); resultread.ValidID(parent) && parent != a.ID {
					hint = " Open the whole panel with peer_status id " + parent + "."
				}
			}
		}
		r.Content = []contentBlock{{Type: "text", Text: label + a.ID + ": status loaded. Read its answers with peer_result id " + a.ID + "." + hint}}
	}
	return r
}

func (s *Server) callInspectorRead(ctx context.Context, raw json.RawMessage, apps bool) (*toolResult, *rpcError) {
	if !apps {
		return nil, &rpcError{Code: -32602, Message: "inspector callback requires the negotiated Apps capability on an experimental server"}
	}
	argv, id, err := inspectorReadArgv(raw)
	if err != nil {
		return errorResult("peer_inspector_read: " + err.Error()), nil
	}
	dir, resolveErr := s.resolveProjectForID(id)
	if resolveErr != nil {
		return errorResult("peer_inspector_read: " + resolveErr.Error()), nil
	}
	return s.callCLI(withCLIDir(ctx, dir), argv), nil
}

func inspectorReadArgv(raw json.RawMessage) ([]string, string, error) {
	var a struct {
		Operation      string  `json:"operation"`
		ID             string  `json:"id"`
		Turn           *int    `json:"turn"`
		Offset         *int64  `json:"offset"`
		MaxBytes       *int    `json:"max_bytes"`
		ExpectedSHA256 *string `json:"expected_sha256"`
	}
	if err := decodeStrict(raw, &a); err != nil {
		return nil, "", fmt.Errorf("invalid arguments: %v", err)
	}
	if !resultread.ValidID(a.ID) {
		return nil, "", errors.New("requires an exact engagement id")
	}
	switch a.Operation {
	case "status":
		if a.Turn != nil || a.Offset != nil || a.MaxBytes != nil || a.ExpectedSHA256 != nil {
			return nil, "", errors.New("status takes an exact id only")
		}
		return []string{"status", "--json", a.ID}, a.ID, nil
	case "result":
		if a.Turn == nil || *a.Turn < 1 {
			return nil, "", errors.New("result requires an exact positive turn")
		}
		max := resultread.DefaultPageBytes
		if a.MaxBytes != nil {
			max = *a.MaxBytes
		}
		argv := []string{"result", "--json", a.ID, "--turn", strconv.Itoa(*a.Turn), "--max-bytes", strconv.Itoa(max)}
		if a.Offset != nil && *a.Offset > 0 {
			argv = append(argv, "--offset", strconv.FormatInt(*a.Offset, 10))
		}
		if a.ExpectedSHA256 != nil {
			argv = append(argv, "--expected-sha256", *a.ExpectedSHA256)
		}
		return argv, a.ID, nil
	}
	return nil, "", errors.New("only status or result reads are allowed")
}

func (s *Server) readInspectorResource(apps bool, era requestEra) (interface{}, *rpcError) {
	if !apps {
		return nil, &rpcError{Code: -32602, Message: "the inspector UI requires the negotiated Apps capability on an experimental server; use peer_status or peer_result"}
	}
	ui := map[string]interface{}{"csp": map[string]interface{}{"connectDomains": []string{}, "resourceDomains": []string{}, "frameDomains": []string{}}, "permissions": map[string]interface{}{}}
	result := map[string]interface{}{"contents": []interface{}{map[string]interface{}{"uri": mcpinspector.ResourceURI, "mimeType": mcpinspector.MIMEType, "text": mcpinspector.View, "_meta": map[string]interface{}{"ui": ui}}}}
	if era == eraModern {
		result["cacheScope"] = cacheScopePublic
		result["ttlMs"] = toolListTTLMillis
	}
	if len(mcpinspector.View) > 49152 {
		return nil, &rpcError{Code: -32603, Message: "inspector UI exceeds its size budget; use peer_status or peer_result"}
	}
	return result, nil
}
