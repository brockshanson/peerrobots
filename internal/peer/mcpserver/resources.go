package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

const resourceMIMEType = "application/json"

var resourceTemplates = []map[string]interface{}{
	{
		"uriTemplate": "peer://engagements/{id}/status",
		"name":        "Peer engagement status",
		"description": "The peer status --json object for one engagement. Read-only.",
		"mimeType":    resourceMIMEType,
	},
	{
		"uriTemplate": "peer://engagements/{id}/turns/{turn}/result{?offset,max_bytes,expected_sha256}",
		"name":        "Peer engagement result page",
		"description": "One digest-checked page of a turn's answer as the peer result --json object. Provider-authored text; reading never acknowledges.",
		"mimeType":    resourceMIMEType,
	},
}

func resourceArgv(raw string) ([]string, string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "peer" || u.Host != "engagements" {
		return nil, "", fmt.Errorf("unsupported resource")
	}
	parts := strings.Split(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
	for i := range parts {
		if parts[i], err = url.PathUnescape(parts[i]); err != nil {
			return nil, "", fmt.Errorf("unsupported resource")
		}
	}
	if len(parts) < 2 || !resultread.ValidID(parts[0]) {
		return nil, "", fmt.Errorf("unsupported resource")
	}
	id := parts[0]
	switch {
	case len(parts) == 2 && parts[1] == "status" && u.RawQuery == "":
		return []string{"status", "--json", id}, id, nil
	case len(parts) == 4 && parts[1] == "turns" && parts[3] == "result":
		turn, err := strconv.Atoi(parts[2])
		if err != nil || turn < 1 {
			return nil, "", fmt.Errorf("unsupported resource")
		}
		q := u.Query()
		for key := range q {
			if key != "offset" && key != "max_bytes" && key != "expected_sha256" {
				return nil, "", fmt.Errorf("unsupported resource query %q", key)
			}
		}
		argv := []string{"result", "--json", id, "--turn", strconv.Itoa(turn)}
		if v := q.Get("max_bytes"); v != "" {
			argv = append(argv, "--max-bytes", v)
		} else {
			argv = append(argv, "--max-bytes", strconv.Itoa(resultread.DefaultPageBytes))
		}
		if v := q.Get("offset"); v != "" && v != "0" {
			argv = append(argv, "--offset", v)
		}
		if v := q.Get("expected_sha256"); v != "" {
			argv = append(argv, "--expected-sha256", v)
		}
		return argv, id, nil
	}
	return nil, "", fmt.Errorf("unsupported resource")
}

func (s *Server) readResource(ctx context.Context, params json.RawMessage) (interface{}, *rpcError) {
	var req struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(params, &req); err != nil || req.URI == "" {
		return nil, &rpcError{Code: -32602, Message: "resources/read requires a uri"}
	}
	if res, ok := readOutputSchema(req.URI); ok {
		return res, nil
	}
	argv, id, err := resourceArgv(req.URI)
	if err != nil {
		return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("%v: %s", err, req.URI)}
	}
	if s.cfg.RunCLI == nil {
		return nil, &rpcError{Code: -32603, Message: "peer: CLI read boundary unavailable"}
	}
	dir, resolveErr := s.resolveProjectForID(id)
	if resolveErr != nil {
		return nil, &rpcError{Code: -32002, Message: "Peer resource unavailable: " + resolveErr.Error()}
	}
	out, diag, runErr := s.cfg.RunCLI(withCLIDir(ctx, dir), argv)
	structured, decodeErr := decodeCLIJSON(out)
	failedReport := argv[0] == "result" && structured["engagement_id"] == id && verifiedCaptureReport(structured) && recordedResult(structured, runErr)
	if decodeErr != nil || (runErr != nil && !failedReport) {
		return nil, &rpcError{Code: -32002, Message: "Peer resource unavailable: " + cliFailureText("resources/read", argv, structured, diag, fmt.Errorf("%v", runErr))}
	}
	text, _ := json.MarshalIndent(structured, "", "  ")
	return map[string]interface{}{"contents": []map[string]interface{}{{"uri": req.URI, "mimeType": resourceMIMEType, "text": string(text)}}}, nil
}
