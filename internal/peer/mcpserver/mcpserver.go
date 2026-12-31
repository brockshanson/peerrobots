// Package mcpserver implements this project's typed tool surface: a
// minimal, dependency-free MCP server speaking JSON-RPC 2.0 over stdio
// (newline-delimited JSON, per the MCP stdio transport), exposing the peer
// verbs as JSON-schema tools for an in-session orchestrator. Each tool
// re-enters the argv CLI for its transaction, so the compatibility rule and
// the fence/refusal contract remain owned by that one verb rather than a
// second in-process implementation here.
//
// go.mod carries no MCP SDK (checked before writing this package); the
// wire surface this server needs — initialize, tools/list, tools/call over
// newline-delimited JSON-RPC — is small enough that hand-rolling it avoids
// pulling a new dependency into a binary whose whole point is a minimal,
// auditable surface.
//
// The one rule this package exists to discharge, non-negotiable: an
// MCP tool has no stderr to relay, so a refusal or failure MUST be reported
// as a tool error result (isError: true) with an actionable first line —
// never a successful result whose content happens to describe a failure. A
// model reads a success envelope as success.
package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	peerrobots "github.com/peerrobots/peerrobots"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/peerrobots/peerrobots/internal/peer/buildinfo"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/mcpinspector"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

const (
	versionModern  = "2026-07-28"
	versionInterim = "2025-11-25"
	versionLegacy  = "2025-06-18"
)

var supportedVersions = []string{versionModern, versionInterim, versionLegacy}

const (
	metaProtocolVersion    = "io.modelcontextprotocol/protocolVersion"
	metaClientCapabilities = "io.modelcontextprotocol/clientCapabilities"
	metaServerInfo         = "io.modelcontextprotocol/serverInfo"
)

const resultTypeComplete = "complete"

const (
	cacheScopePublic  = "public"
	toolListTTLMillis = 300000
)

const codeUnsupportedProtocolVersion = -32022

const maxIdempotencyKeyBytes = 128

func supportsVersion(version string) bool {
	for _, candidate := range supportedVersions {
		if candidate == version {
			return true
		}
	}
	return false
}

func serverIdentity() map[string]interface{} {
	return map[string]interface{}{"name": "peer", "version": buildinfo.NewReport().Version}
}

func serverInfo() map[string]interface{} {
	info := serverIdentity()
	info["title"] = "PeerRobots"
	info["description"] = "Ask and coordinate bounded work by other agents."
	info["icons"] = []map[string]interface{}{{
		"src":      peerIconDataURI,
		"mimeType": "image/svg+xml",
		"sizes":    []string{"64x64"},
	}}
	return info
}

const peerIconDataURI = "data:image/svg+xml,%3Csvg%20xmlns=%22http://www.w3.org/2000/svg%22%20viewBox=%220%200%2064%2064%22%3E%3Crect%20width=%2264%22%20height=%2264%22%20rx=%2214%22%20fill=%22%231C1B1F%22/%3E%3Ccircle%20cx=%2222%22%20cy=%2232%22%20r=%2210%22%20fill=%22%237DD3FC%22/%3E%3Ccircle%20cx=%2242%22%20cy=%2232%22%20r=%2210%22%20fill=%22%23FDE68A%22/%3E%3Cpath%20d=%22M28%2032h8%22%20stroke=%22%231C1B1F%22%20stroke-width=%224%22/%3E%3C/svg%3E"

const defaultMaxOutputTokens = 25000

const bytesPerTokenFloor = 3

const truncationNoticeReserve = 512

// Config configures one Server.
type Config struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer // server-internal logging only — never a tool-result channel
	Getenv func(string) string
	// RunCLI invokes this same peer binary. Read tools reuse the CLI's boundary,
	// digest checks and latest selection; detached asks reuse its durable worker.
	RunCLI func(context.Context, []string) ([]byte, []byte, error)
	// HireAvailable reports whether configured hire authority passes its
	// local checks. peer_hire is listed only when this is true AND the
	// server was started with PEER_MCP_EXPERIMENTAL=1. Nil means unavailable.
	HireAvailable func() bool
	// AllowWorkdirs are the project folders a call may choose with the workdir
	// argument (peer mcp-serve --allow-workdir). Legacy MCP Roots can only
	// disambiguate them after no explicit or unambiguous configured choice.
	// Empty keeps the single state root from the server's own environment.
	AllowWorkdirs   []string
	AttentionFooter bool
	// Limits is the cap this server was started with, for telling the client.
	// The CLI enforces it.
	Limits role.Limits
}

// Server exposes bounded asks and read-only engagement observation over stdio.
type Server struct {
	cfg               Config
	mu                sync.Mutex // serializes Stdout and guards protocol state
	legacyApps        bool
	legacyElicitation bool
	legacyVersion     string
	allow             []string
	// Roots and generic server-to-client pending requests are guarded by mu.
	rootsCapable      bool
	roots             []string
	requestSeq        int
	pending           map[string]*pendingRequest
	inputClosed       bool
	inflight          *inflight
	attention         *attentionTracker
	confirm           *confirmationManager
	engagementProject map[string]string
}

// New builds a Server, defaulting Stdin/Stdout/Stderr/Getenv like the rest
// of cmd/peer does.
func New(cfg Config) *Server {
	if cfg.Stdin == nil {
		cfg.Stdin = os.Stdin
	}
	if cfg.Stdout == nil {
		cfg.Stdout = os.Stdout
	}
	if cfg.Stderr == nil {
		cfg.Stderr = os.Stderr
	}
	if cfg.Getenv == nil {
		cfg.Getenv = os.Getenv
	}
	s := &Server{
		cfg:               cfg,
		pending:           map[string]*pendingRequest{},
		inflight:          newInflight(),
		attention:         newAttentionTracker(),
		confirm:           newConfirmationManager(),
		engagementProject: map[string]string{},
	}
	s.allow = s.canonicalAllowlist()
	return s
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  interface{}     `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int         `json:"code"`
	Message string      `json:"message"`
	Data    interface{} `json:"data,omitempty"`
}

func unsupportedVersionError(requested string) *rpcError {
	return &rpcError{
		Code:    codeUnsupportedProtocolVersion,
		Message: "Unsupported protocol version",
		Data: map[string]interface{}{
			"supported": supportedVersions,
			"requested": requested,
		},
	}
}

type tool struct {
	Name         string          `json:"name"`
	Title        string          `json:"title,omitempty"`
	Description  string          `json:"description"`
	InputSchema  interface{}     `json:"inputSchema"`
	OutputSchema interface{}     `json:"outputSchema,omitempty"`
	Annotations  map[string]bool `json:"annotations"`
	// Meta carries MCP Apps placement for the experimental inspector only.
	Meta map[string]interface{} `json:"_meta,omitempty"`
}

type contentBlock struct {
	Type        string `json:"type"`
	Text        string `json:"text"`
	URI         string `json:"-"`
	Name        string `json:"-"`
	Description string `json:"-"`
	MimeType    string `json:"-"`
}

// MarshalJSON keeps a text block byte-identical to before and gives a
// resource_link block exactly the spec's fields.
func (b contentBlock) MarshalJSON() ([]byte, error) {
	if b.Type == "resource_link" {
		return json.Marshal(struct {
			Type        string `json:"type"`
			URI         string `json:"uri"`
			Name        string `json:"name"`
			Description string `json:"description,omitempty"`
			MimeType    string `json:"mimeType,omitempty"`
		}{b.Type, b.URI, b.Name, b.Description, b.MimeType})
	}
	return json.Marshal(struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{b.Type, b.Text})
}

type toolResult struct {
	Content           []contentBlock         `json:"content"`
	StructuredContent interface{}            `json:"structuredContent,omitempty"`
	IsError           bool                   `json:"isError,omitempty"`
	ResultType        string                 `json:"resultType,omitempty"`
	Meta              map[string]interface{} `json:"_meta,omitempty"`
}

type inputRequiredResult struct {
	ResultType    string                   `json:"resultType"`
	InputRequests map[string]elicitRequest `json:"inputRequests"`
	RequestState  string                   `json:"requestState"`
	Meta          map[string]interface{}   `json:"_meta,omitempty"`
}

func errorResult(text string) *toolResult {
	return &toolResult{Content: []contentBlock{{Type: "text", Text: text}}, IsError: true}
}

const (
	peerAskOutputSchemaRef      = "https://peerrobots/schemas/peer-ask-output.v1.json"
	peerStatusOutputSchemaRef   = "https://peerrobots/schemas/peer-status.v1.json"
	peerResultOutputSchemaRef   = "https://peerrobots/schemas/peer-result.v1.json"
	peerFindingsOutputSchemaRef = "https://peerrobots/schemas/findings.v1.json"
	peerOverviewOutputSchemaRef = "https://peerrobots/schemas/peer-overview.v1.json"
	peerDoctorOutputSchemaRef   = "https://peerrobots/schemas/doctor.v1.json"
)

func cliOutputSchema(refs ...string) map[string]interface{} {
	defs := map[string]interface{}{}
	for _, ref := range refs {
		bundleSchema(ref, defs)
	}
	out := map[string]interface{}{"$schema": "https://json-schema.org/draft/2020-12/schema", "type": "object", "$defs": defs}
	if len(refs) == 1 {
		out["allOf"] = []interface{}{map[string]interface{}{"$ref": refs[0]}}
		return out
	}
	any := []interface{}{}
	for _, ref := range refs {
		any = append(any, map[string]interface{}{"$ref": ref})
	}
	out["anyOf"] = any
	return out
}

const schemaIDPrefix = "https://peerrobots/schemas/"

func schemaDocument(name string) map[string]interface{} {
	id := schemaIDPrefix + name
	raw, err := peerrobots.Schema(name)
	if err != nil {
		panic(fmt.Sprintf("mcpserver: outputSchema references unpublished schema %s: %v", id, err))
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(raw, &doc); err != nil || doc["$id"] != id {
		panic(fmt.Sprintf("mcpserver: schema %s does not declare $id %s", name, id))
	}
	return doc
}

var envelopeLeaves = func() map[string]interface{} {
	const name = "envelope.v1.json"
	doc := schemaDocument(name)
	leaves := map[string]interface{}{}
	for _, group := range []string{"properties", "$defs"} {
		fields, _ := doc[group].(map[string]interface{})
		for field, schema := range fields {
			raw, err := json.Marshal(schema)
			if err == nil && !strings.Contains(string(raw), `"$`) {
				leaves[schemaIDPrefix+name+"#/"+group+"/"+field] = schema
			}
		}
	}
	return leaves
}()

func bundleSchema(ref string, defs map[string]interface{}) {
	id := strings.SplitN(ref, "#", 2)[0]
	if !strings.HasPrefix(id, schemaIDPrefix) {
		return
	}
	name := strings.TrimPrefix(id, schemaIDPrefix)
	key := strings.TrimSuffix(name, ".json")
	if _, done := defs[key]; done {
		return
	}
	doc := schemaDocument(name)
	var strip func(interface{}) interface{}
	strip = func(v interface{}) interface{} {
		switch x := v.(type) {
		case map[string]interface{}:
			if ref, ok := x["$ref"].(string); ok && len(x) == 1 {
				if leaf, ok := envelopeLeaves[ref]; ok {
					return strip(leaf)
				}
			}
			out := map[string]interface{}{}
			for k, child := range x {
				if k == "description" || k == "$comment" || k == "examples" {
					if _, isString := child.(string); isString || k == "examples" {
						continue
					}
				}
				out[k] = strip(child)
			}
			return out
		case []interface{}:
			out := make([]interface{}, len(x))
			for i, child := range x {
				out[i] = strip(child)
			}
			return out
		}
		return v
	}
	doc = strip(doc).(map[string]interface{})
	stripCLIOnlyPanelSchema(name, doc)
	defs[key] = doc
	var walk func(interface{})
	walk = func(v interface{}) {
		switch x := v.(type) {
		case map[string]interface{}:
			for k, child := range x {
				if r, ok := child.(string); ok && k == "$ref" {
					bundleSchema(r, defs)
				} else {
					walk(child)
				}
			}
		case []interface{}:
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(doc)
}

func stripCLIOnlyPanelSchema(name string, doc map[string]interface{}) {
	defs, _ := doc["$defs"].(map[string]interface{})
	switch name {
	case "peer-ask-output.v1.json":
		voice, _ := defs["panel_voice"].(map[string]interface{})
		properties, _ := voice["properties"].(map[string]interface{})
		for _, key := range []string{"label", "testimony", "external_text"} {
			delete(properties, key)
		}
		properties["origin"] = map[string]interface{}{"const": "provider"}
		delete(voice, "allOf")
		properties["engagement_id"] = map[string]interface{}{"type": "string", "pattern": "^eng_[0-9abcdefghjkmnpqrstvwxyz]{26}$"}
		panel, _ := defs["panel"].(map[string]interface{})
		panelProperties, _ := panel["properties"].(map[string]interface{})
		delete(panelProperties, "synthesis")
	case "peer-result.v1.json":
		properties, _ := doc["properties"].(map[string]interface{})
		properties["synthesis"] = map[string]interface{}{"type": "object"}
		delete(defs, "synthesis")
	}
}

var peerAskTool = tool{
	Name:         "peer_ask",
	Title:        "Ask a peer or a panel",
	Annotations:  map[string]bool{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false, "openWorldHint": true},
	Description:  "Ask Codex, Gemini, Claude, or Copilot for a bounded second opinion. peer_ask spends the chosen provider's quota; peer_status, peer_result and peer_doctor spend none. For anything that may run longer than a minute, call peer_ask with detach=true, then check peer_status and read the answer with peer_result; the work continues if the chat closes. For seat=codex, this asks OpenAI's Codex agent using the account Codex is signed in with, usually your company ChatGPT account; it cannot see or change your ChatGPT chats, memory, Projects, or custom GPTs. By default the agent can read your project, except credential files peer hides, and what it reads goes to its provider. It can't change the project. The answer is saved with a durable engagement id. A refusal or an agent failure is returned as a tool error.",
	OutputSchema: cliOutputSchema(peerAskOutputSchemaRef),
	InputSchema: map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"seat": map[string]interface{}{
				"type":        "string",
				"pattern":     seatNamePattern,
				"description": "Which agent answers: " + strings.Join(askSeatEnum, ", ") + "; agy means gemini. For a second view, choose one other than your own. Typical cost of one ask with a 4 KB request: codex $0.15 and gemini $0.03 at list price, claude $0.11 as the provider reported. Copilot uses premium requests or AI credits. Codex and gemini on a subscription are not billed per token.",
			},
			"request": map[string]interface{}{
				"type":        "string",
				"description": "The question or instruction to send.",
			},
			"detach": map[string]interface{}{
				"type": "boolean", "description": "Return an engagement id immediately. Check it with peer_status, then read peer_result. The work continues if this server stops.",
			},
			"wait_seconds": map[string]interface{}{
				"type": "integer", "minimum": 1, "maximum": maxAskWaitSeconds,
				"description": "Without detach: wait at most this long for the answer (default 45; some hosts stop a tool call at 60). If it is not ready, the call returns the engagement id, still_running and next_check_after_seconds. The work keeps running; read it later with peer_result.",
			},
			"model": map[string]interface{}{
				"type":        "string",
				"description": "Model for this call. Omit it to use the agent's configured default.",
			},
			"effort": map[string]interface{}{
				"type":        "string",
				"description": "Reasoning effort, codex only: low, medium, high or xhigh, depending on the model. Omit it to use the configured default. Refused for any other agent.",
			},
			"review": map[string]interface{}{
				"type":        "string",
				"description": "Git revision, A..B or A...B to review. Attaches review.diff and the changed files from the project folder. The limits of attach apply.",
			},
			"attach": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": "string"},
				"maxItems":    engage.AttachmentCountLimit,
				"description": "Files to copy into the agent's scratch folder for this ask, relative to the project folder or absolute inside it. Up to 64 files, 1 MiB each, 8 MiB in total.",
			},
			"voices": map[string]interface{}{
				"type": "array", "minItems": minPanelVoices, "maxItems": maxPanelVoices,
				"items": map[string]interface{}{"type": "object", "required": []string{"seat"}, "additionalProperties": false, "properties": map[string]interface{}{
					"role":    map[string]interface{}{"type": "string", "maxLength": 64, "description": "A role for this voice. Use instead of persona."},
					"seat":    map[string]interface{}{"type": "string", "pattern": seatNamePattern},
					"persona": map[string]interface{}{"type": "string", "maxLength": maxPanelPersonaLen, "description": "One line: the role this voice answers from."},
				}},
				"description": "A panel instead of one agent: each voice is an agent with an optional persona, and an agent may repeat with different personas. All voices answer the same request under one parent id; the answer lists every voice in order with a token total. Use instead of seat.",
			},
			"seats": map[string]interface{}{
				"type": "array", "minItems": minPanelVoices, "maxItems": maxPanelVoices, "items": map[string]interface{}{"type": "string", "pattern": seatNamePattern},
				"description": "A panel of agents without personas. Use instead of seat.",
			},
			"context": map[string]interface{}{
				"type":        "string",
				"description": "A file in the project folder that every voice receives as shared, labelled context (copied when the call starts).",
			},
			"role":         roleArgSchema,
			"define_roles": defineRolesArgSchema,
			"answer_format": map[string]interface{}{
				"type":        "string",
				"description": "A file in the project folder with an outline every voice follows, so answers can be compared.",
			},
			"findings": map[string]interface{}{
				"type":        "boolean",
				"description": "Ask the agent to end its answer with a list of findings in JSON. Read the list with peer_result(findings=true).",
			},
			"idempotency_key": map[string]interface{}{
				"type":        "string",
				"minLength":   1,
				"maxLength":   maxIdempotencyKeyBytes,
				"description": "Makes a retry safe: repeating the same call with the same key returns the first engagement and spends nothing. The same key with different arguments is refused. Use a new key for a new request.",
			},
		},
		"required":             []string{"request"},
		"additionalProperties": false,
	},
}

// Run reads newline-delimited JSON-RPC requests from Stdin and writes
// responses to Stdout until Stdin closes (EOF) or ctx is done. It never
// treats an unrecognized tool call, refusal, or provider failure as a
// reason to stop serving — those are always JSON-RPC results, malformed or
// unparseable framing is a protocol-level error response, and only EOF or a
// write failure ends the loop.
//
// tools/call runs concurrently (concurrency.go); every other
// method is answered inline on the reader, so ping, list calls and
// notifications/cancelled are served while a long ask is in flight.
// Responses can therefore arrive out of request order, which JSON-RPC allows.
func (s *Server) Run(ctx context.Context) error {
	ctx, stop := context.WithCancel(ctx)
	// On EOF, finish the calls already in flight before returning, so a
	// client that writes its last request and closes stdin still gets the
	// answer. A call waiting on the client can never be answered after EOF,
	// so those waits are failed instead of cancelling every call.
	defer stop()
	defer s.inflight.wg.Wait()
	reader := bufio.NewReader(s.cfg.Stdin)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line, readErr := reader.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			if id, ok := concurrentCall(trimmed); ok {
				s.startCall(ctx, id, trimmed)
			} else {
				s.handleLine(ctx, trimmed)
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				s.failPendingAfterEOF()
				return nil
			}
			return fmt.Errorf("mcpserver: read stdin: %w", readErr)
		}
	}
}

type requestEra int

const (
	eraLegacy requestEra = iota
	eraModern
)

func classify(params json.RawMessage) (requestEra, *rpcError) {
	if len(params) == 0 {
		return eraLegacy, nil
	}
	var envelope struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	if err := json.Unmarshal(params, &envelope); err != nil {
		return eraLegacy, nil
	}
	raw, ok := envelope.Meta[metaProtocolVersion]
	if !ok {
		return eraLegacy, nil
	}
	var version string
	if err := json.Unmarshal(raw, &version); err != nil {
		return eraModern, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid params: %s must be a string", metaProtocolVersion)}
	}
	if !supportsVersion(version) {
		return eraModern, unsupportedVersionError(version)
	}
	if _, ok := envelope.Meta[metaClientCapabilities]; !ok {
		return eraModern, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid params: %s is required on every request under %s", metaClientCapabilities, versionModern)}
	}
	return eraModern, nil
}

func decorate(result interface{}, era requestEra) interface{} {
	if era != eraModern || result == nil {
		return result
	}
	switch typed := result.(type) {
	case *toolResult:
		if typed.ResultType == "" {
			typed.ResultType = resultTypeComplete
		}
		if typed.Meta == nil {
			typed.Meta = make(map[string]interface{})
		}
		typed.Meta[metaServerInfo] = serverIdentity()
		return typed
	case *inputRequiredResult:
		typed.Meta = map[string]interface{}{metaServerInfo: serverIdentity()}
		return typed
	case map[string]interface{}:
		typed["resultType"] = resultTypeComplete
		typed["_meta"] = map[string]interface{}{metaServerInfo: serverIdentity()}
		return typed
	default:
		return result
	}
}

func (s *Server) handleLine(ctx context.Context, line string) {
	var req rpcRequest
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		s.writeError(nil, -32700, fmt.Sprintf("parse error: %v", err))
		return
	}

	isNotification := len(req.ID) == 0
	if req.Method == "" && !isNotification && isResponse(line) {
		s.handleResponse([]byte(line))
		return
	}
	era, eraErr := classify(req.Params)
	if eraErr != nil {
		if isNotification {
			return
		}
		s.writeErrorWith(req.ID, eraErr)
		return
	}
	result, rpcErr := s.dispatch(ctx, req, era)
	result = decorate(result, era)
	if isNotification || s.cancelledByClient(ctx) {
		return
	}
	if rpcErr != nil {
		s.writeError(req.ID, rpcErr.Code, rpcErr.Message)
		return
	}
	s.writeResult(req.ID, result)
}

func (s *Server) dispatch(ctx context.Context, req rpcRequest, era requestEra) (interface{}, *rpcError) {
	switch req.Method {
	case "initialize":
		s.noteLegacyApps(req.Params)
		if era == eraLegacy {
			s.noteLegacyRoots(req.Params)
			s.noteLegacyElicitation(req.Params)
		}
		return map[string]interface{}{
			"protocolVersion": negotiate(req.Params),
			"capabilities":    s.serverCapabilities(),
			"serverInfo":      serverInfo(),
			"instructions":    s.instructions(),
		}, nil
	case "notifications/initialized", "notifications/roots/list_changed":
		if era == eraLegacy {
			s.requestRoots()
		}
		return nil, nil
	case "server/discover":
		return s.discover(era)
	case "tools/list":
		tools := s.listedTools(s.appsNegotiated(req.Params, era))
		if era == eraModern {
			tools = modernTools(tools)
		}
		result := map[string]interface{}{"tools": tools}
		if era == eraModern {
			result["ttlMs"] = toolListTTLMillis
			result["cacheScope"] = cacheScopePublic
		}
		return result, nil
	case "tools/call":
		return s.handleToolsCall(ctx, req.Params, era)
	case "resources/list":
		return map[string]interface{}{"resources": s.outputSchemaResources()}, nil
	case "prompts/list":
		return promptsList(era), nil
	case "prompts/get":
		return promptsGet(req.Params)
	case "completion/complete":
		return s.complete(ctx, req.Params)
	case "resources/templates/list":
		return map[string]interface{}{"resourceTemplates": resourceTemplates}, nil
	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		if json.Unmarshal(req.Params, &p) == nil && p.URI == mcpinspector.ResourceURI {
			return s.readInspectorResource(s.appsNegotiated(req.Params, era), era)
		}
		return s.readResource(ctx, req.Params)
	case "ping":
		return map[string]interface{}{}, nil
	case "notifications/cancelled":
		s.cancelRequest(req.Params)
		return nil, nil
	default:
		return nil, &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)}
	}
}

func (s *Server) discover(era requestEra) (interface{}, *rpcError) {
	if era != eraModern {
		return nil, &rpcError{Code: -32601, Message: "method not found: server/discover (a 2026-07-28 method; send it with _meta)"}
	}
	return map[string]interface{}{
		"supportedVersions": supportedVersions,
		"capabilities":      s.serverCapabilities(),
		"serverInfo":        serverInfo(),
		"instructions":      s.instructions(),
		"ttlMs":             toolListTTLMillis,
		"cacheScope":        cacheScopePublic,
	}, nil
}

func (s *Server) handleToolsCall(ctx context.Context, params json.RawMessage, era requestEra) (interface{}, *rpcError) {
	var call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &call); err != nil {
		return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid params: %v", err)}
	}
	originalArgs := call.Arguments
	args, dir, err := s.takeWorkdir(call.Name, call.Arguments, era)
	if err != nil {
		return errorResult(call.Name + ": " + err.Error()), nil
	}
	call.Arguments = args
	ctx = withCLIDir(ctx, dir)
	ctx = s.withProgress(ctx, params)
	res, rpcErr := s.callTool(ctx, call.Name, call.Arguments, dir, params, era)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if completed, ok := res.(*toolResult); ok {
		if err := s.bindExplicitRead(call.Name, originalArgs, dir, completed); err != nil {
			return errorResult(call.Name + ": " + err.Error()), nil
		}
		return s.withAttention(ctx, call.Name, call.Arguments, completed), nil
	}
	return res, nil
}

func (s *Server) callTool(ctx context.Context, name string, args json.RawMessage, dir string, params json.RawMessage, era requestEra) (interface{}, *rpcError) {
	switch name {
	case peerStatusTool.Name, peerResultTool.Name, peerSteerTool.Name, peerDoctorTool.Name, peerAckTool.Name:
		return s.callCLITool(ctx, name, args), nil
	case peerHireTool.Name:
		return s.callHire(ctx, args), nil
	case peerHireReviewTool.Name:
		return s.callHireReview(ctx, args), nil
	case peerHireLandTool.Name:
		return s.callHireLand(ctx, args, params, era), nil
	case peerHireAbandonTool.Name:
		return s.callHireAbandon(ctx, args, params, era), nil
	case peerConfirmProbeTool.Name:
		return s.callConfirmProbe(ctx, args, params, era), nil
	case peerInspectTool.Name:
		return s.callInspect(ctx, args), nil
	case peerInspectorReadTool.Name:
		return s.callInspectorRead(ctx, args, s.appsNegotiated(params, era))
	case peerAccessTool.Name:
		return s.callAccess(ctx, args), nil
	case peerJudgeTool.Name:
		return s.callPeerJudge(ctx, args, dir), nil
	case peerAskTool.Name:
		res, err := s.callPeerAsk(ctx, args, dir)
		if err != nil {
			return errorResult(fmt.Sprintf("peer_ask: %v", err)), nil
		}
		return res, nil
	default:
		return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool: %s", name)}
	}
}

type askToolArgs struct {
	roleArgs
	Seat           string          `json:"seat"`
	Request        string          `json:"request"`
	Model          string          `json:"model"`
	Effort         string          `json:"effort"`
	Detach         bool            `json:"detach"`
	Attach         []string        `json:"attach"`
	WaitSeconds    *int            `json:"wait_seconds"`
	Seats          []string        `json:"seats"`
	Voices         []panelVoiceArg `json:"voices"`
	Context        string          `json:"context"`
	AnswerFormat   string          `json:"answer_format"`
	Findings       bool            `json:"findings"`
	Review         *string         `json:"review"`
	IdempotencyKey string          `json:"idempotency_key"`
}

func (s *Server) callPeerAsk(ctx context.Context, argsRaw json.RawMessage, dir string) (*toolResult, error) {
	var args askToolArgs
	if err := decodeStrict(argsRaw, &args); err != nil {
		return errorResult(fmt.Sprintf("peer_ask: invalid arguments: %v", err)), nil
	}
	forms := 0
	for _, set := range []bool{args.Seat != "", len(args.Seats) > 0, len(args.Voices) > 0} {
		if set {
			forms++
		}
	}
	if forms != 1 || args.Request == "" {
		return errorResult(`peer_ask requires a non-empty "request" and exactly one of "seat", "seats" or "voices"`), nil
	}
	args.Seat = seats.Canonical(args.Seat)
	for _, seat := range args.Seats {
		args.Voices = append(args.Voices, panelVoiceArg{Seat: seat})
	}
	// A lone dash tells `peer ask` to read its brief from stdin. This server's
	// stdin is the MCP protocol stream, never caller content; admitting it
	// would turn a visible request into an empty or protocol-consuming brief.
	if args.Request == "-" {
		return errorResult(`peer_ask: "request" must not be "-"; send the request text directly`), nil
	}
	if args.Review != nil && (*args.Review == "" || strings.HasPrefix(*args.Review, "-")) {
		return errorResult("peer_ask: --review requires a range"), nil
	}
	if args.IdempotencyKey != "" && (len(args.IdempotencyKey) > maxIdempotencyKeyBytes || !utf8.ValidString(args.IdempotencyKey)) {
		return errorResult(fmt.Sprintf(`peer_ask: "idempotency_key" must be 1 to %d bytes of UTF-8`, maxIdempotencyKeyBytes)), nil
	}

	wait, err := waitSecondsArg(args.WaitSeconds, "peer_ask")
	if err != nil {
		return errorResult(err.Error()), nil
	}
	if args.Seat == "claude-consult" {
		return errorResult(`peer_ask: agent "claude-consult" was removed; use "claude" instead`), nil
	}
	var voiceArgv []string
	if len(args.Voices) > 0 {
		if voiceArgv, err = panelVoiceArgv(args.Voices); err != nil {
			return errorResult("peer_ask: " + err.Error()), nil
		}
	} else if !validAskSeat(args.Seat) {
		return errorResult(fmt.Sprintf("peer_ask: seat must be one of %s, got %q", strings.Join(askSeatEnum, ", "), args.Seat)), nil
	}
	if args.Detach && args.WaitSeconds != nil {
		return errorResult("peer_ask: wait_seconds bounds a synchronous ask; it has no meaning with detach=true"), nil
	}
	paths := append([]string(nil), args.Attach...)
	for _, path := range []string{args.Context, args.AnswerFormat} {
		if path != "" {
			paths = append(paths, expandHome(path))
		}
	}
	if denied := deniedStartResult(peerAskTool.Name, dir, paths); denied != nil {
		return denied, nil
	}
	if args.Review != nil {
		if err := s.reviewWorkdirAllowed(dir); err != nil {
			return errorResult("peer_ask: review refused: " + err.Error()), nil
		}
	}
	if _, err := s.freezeAttachments(args.Attach, dir); err != nil {
		return errorResult("peer_ask: attachment refused: " + err.Error()), nil
	}
	for _, f := range []struct{ name, path string }{{"context", args.Context}, {"answer_format", args.AnswerFormat}} {
		if f.path == "" {
			continue
		}
		if _, err := s.freezeAttachments([]string{f.path}, dir); err != nil {
			return errorResult(fmt.Sprintf("peer_ask: %s refused: %s", f.name, strings.Replace(err.Error(), "attachment 1", f.name, 1))), nil
		}
	}
	argv := []string{"ask", args.Seat, "--detach", "--json"}
	if len(voiceArgv) > 0 {
		argv = append(append([]string{"ask"}, voiceArgv...), "--detach", "--json")
	}
	if args.Context != "" {
		argv = append(argv, "--context", expandHome(args.Context))
	}
	if args.AnswerFormat != "" {
		argv = append(argv, "--answer-format", expandHome(args.AnswerFormat))
	}
	if args.Findings {
		argv = append(argv, "--findings")
	}
	for _, a := range args.Attach {
		argv = append(argv, "--attach", expandHome(a))
	}
	if args.Model != "" {
		argv = append(argv, "--model", args.Model)
	}
	if args.Effort != "" {
		argv = append(argv, "--effort", args.Effort)
	}
	if args.Review != nil {
		argv = append(argv, "--review", *args.Review)
	}
	if args.IdempotencyKey != "" {
		argv = append(argv, "--idempotency-key", args.IdempotencyKey)
	}
	roleArgv, err := args.roleArgs.argv()
	if err != nil {
		return errorResult("peer_ask: " + err.Error()), nil
	}
	argv = append(append(argv, roleArgv...), "--", args.Request)
	if len(voiceArgv) > 0 {
		return s.callPanelAsk(ctx, argv, args.Detach, wait), nil
	}
	if args.Detach {
		return s.callCLI(ctx, argv), nil
	}
	return s.callTimedAsk(ctx, argv, wait), nil
}

type receiptFacts struct {
	steerable bool
	elapsedMS *int64
	cost      map[string]interface{}
	answerAt  string
	honor     []map[string]interface{}
	warnings  []string
}

func receiptFactsFromStructured(structured map[string]interface{}) receiptFacts {
	facts := receiptFacts{}
	if steps, ok := structured["next_steps"].([]interface{}); ok {
		for _, step := range steps {
			mcp, _ := step.(map[string]interface{})["mcp"].(map[string]interface{})
			facts.steerable = facts.steerable || mcp["tool"] == "peer_steer"
		}
	}
	if ms, ok := structured["elapsed_ms"].(float64); ok && ms >= 0 {
		v := int64(ms)
		facts.elapsedMS = &v
	}
	facts.cost, _ = structured["cost"].(map[string]interface{})
	if response, ok := structured["response"].(map[string]interface{}); ok {
		facts.answerAt, _ = response["blob_path"].(string)
	}
	warnings, _ := structured["warnings"].([]interface{})
	for _, w := range warnings {
		if text, _ := w.(string); strings.HasPrefix(text, resultread.UntestedVersionPrefix) || strings.HasPrefix(text, resultread.NoSandboxPrefix) || strings.HasPrefix(text, resultread.SignInPrefix) || strings.HasPrefix(text, resultread.NoComparisonPrefix) {
			facts.warnings = append(facts.warnings, text)
		}
	}
	if fence, ok := structured["fence"].(map[string]interface{}); ok {
		honor, _ := fence["honor"].([]interface{})
		for _, h := range honor {
			if slat, ok := h.(map[string]interface{}); ok {
				facts.honor = append(facts.honor, slat)
			}
		}
	}
	return facts
}

func (f receiptFacts) elapsedText() string {
	if f.elapsedMS == nil {
		return "unavailable"
	}
	d := time.Duration(*f.elapsedMS) * time.Millisecond
	if d < time.Second {
		return d.String()
	}
	return d.Round(time.Second).String()
}

func (f receiptFacts) costText() string {
	if f.cost == nil {
		return "unavailable"
	}
	parts := []string{}
	if tokens, ok := f.cost["tokens"].(float64); ok {
		parts = append(parts, fmt.Sprintf("%d tokens", int64(tokens)))
	}
	if micros, ok := f.cost["charged_micros"].(float64); ok {
		parts = append(parts, fmt.Sprintf("$%.4f charged", micros/1e6))
	}
	if micros, ok := f.cost["list_equivalent_micros"].(float64); ok {
		basis, _ := f.cost["list_basis"].(string)
		parts = append(parts, fmt.Sprintf("$%.4f list-equivalent (%s, never a charge)", micros/1e6, basis))
	}
	reason, _ := f.cost["estimate_withheld"].(string)
	if len(parts) == 0 {
		if reason == "" {
			return "unavailable"
		}
		return "unavailable (" + reason + ")"
	}
	return strings.Join(parts, ", ")
}

func (f receiptFacts) nextText(id string) string {
	if f.steerable {
		return fmt.Sprintf("Next: to reply in the same session, call peer_steer with id %s and your message. To read it again, call peer_result with id %s.", id, id)
	}
	return fmt.Sprintf("Next: to read it again, call peer_result with id %s. For a new ask, call peer_ask; the agent won't see this answer, so quote what it needs.", id)
}

func (f receiptFacts) answerFileText() string {
	if f.answerAt == "" {
		return "unavailable"
	}
	return "saved on this computer (path in response.blob_path)"
}

func (f receiptFacts) fenceText() string {
	if len(f.honor) == 0 {
		return "every requested limit enforced; file reads are limited separately: an ask to the project where peer can hold it there, a hire only by a role or policy" + f.warningText()
	}
	names := []string{}
	for _, slat := range f.honor {
		name, _ := slat["slat"].(string)
		reason, _ := slat["honor_reason"].(string)
		if reason == "" {
			reason = "unset"
		}
		names = append(names, fmt.Sprintf("%s (%s)", fence.Label(fence.Slat(name)), reason))
	}
	return "not enforced on " + strings.Join(names, ", ") + "; the agent was only asked to keep to these limits. File reads are limited separately: an ask to the project where peer can hold it there, a hire only by a role or policy" + f.warningText()
}

func (f receiptFacts) warningText() string {
	text := ""
	for _, warning := range f.warnings {
		text += ". Warning: " + strings.TrimSuffix(warning, ".")
	}
	return text
}

func answerReceipt(receipt resultjson.Receipt, model, id string, turn int, facts receiptFacts) string {
	return strings.Join([]string{
		"Answered by: " + receipt.Answerer,
		fmt.Sprintf("Model: %s · Elapsed: %s · Cost: %s", model, facts.elapsedText(), facts.costText()),
		"Fence: " + facts.fenceText(),
		fmt.Sprintf("Answer file: %s · Record: %s Allowance: %s", facts.answerFileText(), receipt.RecordLocation, receipt.Allowance),
		facts.nextText(id),
	}, "\n")
}

func answerReceiptReserve(receipt resultjson.Receipt, model, id string, turn int, facts receiptFacts) int {
	return len(answerReceipt(receipt, model, id, turn, facts)) + 2 // separating blank line
}

func trustLabelReserve(label string) int {
	if label == "" {
		return 0
	}
	return len(label) + 2
}

func answerText(answer, notice, trustLabel string, receipt resultjson.Receipt, model, id string, turn int, facts receiptFacts) string {
	parts := []string{}
	if trustLabel != "" {
		parts = append(parts, trustLabel)
	}
	parts = append(parts, answer)
	if notice != "" {
		parts = append(parts, notice)
	}
	parts = append(parts, answerReceipt(receipt, model, id, turn, facts))
	return strings.Join(parts, "\n\n")
}

func (s *Server) outputBudgetBytes() int {
	tokens := defaultMaxOutputTokens
	if raw := strings.TrimSpace(s.cfg.Getenv("MAX_MCP_OUTPUT_TOKENS")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			tokens = parsed
		}
	}
	return tokens * bytesPerTokenFloor
}

func truncateBody(body string, budget int, recovery string, tokens int) (string, string, bool) {
	if budget < 0 {
		budget = 0
	}
	if len(body) <= budget {
		return body, "", false
	}
	kept := body[:budget]
	for len(kept) > 0 && !utf8.ValidString(kept) {
		kept = kept[:len(kept)-1]
	}
	if recovery == "" {
		recovery = "peer_result structuredContent"
	}
	notice := fmt.Sprintf(
		"peer: RESPONSE TRUNCATED — showing the first %d of %d bytes.\n"+
			"This is not the whole answer; the host accepts %d tokens per result. "+
			"The rest is in %s.",
		len(kept), len(body), tokens, recovery)
	return kept, notice, true
}

func negotiate(params json.RawMessage) string {
	requested := ""
	if len(params) > 0 {
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if err := json.Unmarshal(params, &p); err == nil {
			requested = p.ProtocolVersion
		}
	}
	if requested != "" && supportsVersion(requested) {
		return requested
	}
	return versionInterim
}

func (s *Server) writeErrorWith(id json.RawMessage, err *rpcError) {
	s.write(rpcResponse{JSONRPC: "2.0", ID: id, Error: err})
}

func (s *Server) writeResult(id json.RawMessage, result interface{}) {
	s.write(rpcResponse{JSONRPC: "2.0", ID: id, Result: result})
}

func (s *Server) writeError(id json.RawMessage, code int, message string) {
	s.write(rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}})
}

func (s *Server) write(resp rpcResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := json.Marshal(resp)
	if err != nil {
		fmt.Fprintf(s.cfg.Stderr, "mcpserver: marshal response: %v\n", err)
		return
	}
	data = append(data, '\n')
	if _, err := s.cfg.Stdout.Write(data); err != nil {
		fmt.Fprintf(s.cfg.Stderr, "mcpserver: write response: %v\n", err)
	}
}

func (s *Server) listedTools(apps bool) []tool {
	tools := []tool{s.withWorkdir(peerAskTool), s.withWorkdir(peerStatusTool), s.withWorkdir(peerResultTool), s.withWorkdir(peerSteerTool), s.withWorkdir(peerJudgeTool), peerDoctorTool, s.withWorkdir(peerAckTool), s.withWorkdir(peerAccessTool)}
	if s.hireListed() {
		lifecycle := s.hireLifecycleOptedIn()
		tools = append(tools, listedHireTool(lifecycle), peerHireReviewTool)
		if lifecycle {
			tools = append(tools, peerHireLandTool, peerHireAbandonTool)
		}
	}
	if s.confirmProbeListed() {
		tools = append(tools, peerConfirmProbeTool)
	}
	tools = append(tools, s.inspectorTools(apps)...)
	return tools
}
