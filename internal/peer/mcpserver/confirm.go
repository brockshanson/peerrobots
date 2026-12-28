package mcpserver

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

const (
	confirmProbeEnv         = "PEER_MCP_CONFIRM_PROBE"
	confirmInputID          = "confirm"
	resultTypeInputRequired = "input_required"
	confirmStateTTL         = 10 * time.Minute
	defaultElicitTimeout    = 2 * time.Minute
)

const (
	confirmCodeUnavailable       = "elicitation_unavailable"
	confirmCodeTimeout           = "elicitation_timeout"
	confirmCodeCancelled         = "elicitation_cancelled"
	confirmCodeStateInvalid      = "confirmation_state_invalid"
	confirmCodeExpired           = "confirmation_state_expired"
	confirmCodeReplay            = "confirmation_state_replayed"
	confirmCodeArgumentsMismatch = "confirmation_arguments_mismatch"
	confirmCodeBindingMismatch   = "confirmation_binding_mismatch"
	confirmCodeResponseInvalid   = "confirmation_response_invalid"
	confirmCodeInternal          = "confirmation_internal_error"
)

// ErrElicitationUnavailable lets a destructive tool refuse before effects
// when the host did not declare that it can answer form elicitation requests.
var ErrElicitationUnavailable = errors.New("elicitation unavailable")

type DecisionAction string

const (
	DecisionAccept        DecisionAction = "accept"
	DecisionDecline       DecisionAction = "decline"
	DecisionCancel        DecisionAction = "cancel"
	DecisionInputRequired DecisionAction = resultTypeInputRequired
)

type Decision struct {
	Action  DecisionAction
	Interim *inputRequiredResult
}

// Accepted reports whether the host explicitly authorized the action; no other decision authorizes effects.
func (d Decision) Accepted() bool { return d.Action == DecisionAccept }

type Prompt struct {
	Message string
	Binding []byte
}

type ConfirmationCall struct {
	Tool      string
	Arguments json.RawMessage
	Params    json.RawMessage
	Era       requestEra
}

type confirmOption struct {
	probeWithoutElicitationCapability bool
}

var allowProbeWithoutElicitationCapability = confirmOption{probeWithoutElicitationCapability: true}

type Confirmer interface {
	Confirm(context.Context, ConfirmationCall, Prompt, ...confirmOption) (Decision, error)
}

var _ Confirmer = (*Server)(nil)

type ConfirmationError struct {
	Code    string
	Message string
}

func (e *ConfirmationError) Error() string { return e.Code + ": " + e.Message }

func (e *ConfirmationError) Unwrap() error {
	if e.Code == confirmCodeUnavailable {
		return ErrElicitationUnavailable
	}
	return nil
}

func confirmError(code, message string) error {
	return &ConfirmationError{Code: code, Message: message}
}

type elicitRequest struct {
	Mode            string                 `json:"mode,omitempty"`
	Message         string                 `json:"message"`
	RequestedSchema map[string]interface{} `json:"requestedSchema"`
}

type elicitResult struct {
	Action  DecisionAction             `json:"action"`
	Content map[string]json.RawMessage `json:"content,omitempty"`
}

type sealedConfirmation struct {
	Version         int    `json:"version"`
	Session         string `json:"session"`
	Tool            string `json:"tool"`
	ArgumentsSHA256 string `json:"arguments_sha256"`
	Binding         string `json:"binding"`
	ExpiresAt       int64  `json:"expires_at"`
	Nonce           string `json:"nonce"`
}

type confirmationManager struct {
	aead          cipher.AEAD
	initErr       error
	session       string
	now           func() time.Time
	legacyTimeout time.Duration
	mu            sync.Mutex
	issued        map[string]int64
}

func newConfirmationManager() *confirmationManager {
	m := &confirmationManager{now: time.Now, legacyTimeout: defaultElicitTimeout, issued: map[string]int64{}}
	key := make([]byte, 32)
	session := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		m.initErr = err
		return m
	}
	if _, err := io.ReadFull(rand.Reader, session); err != nil {
		m.initErr = err
		return m
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		m.initErr = err
		return m
	}
	m.aead, err = cipher.NewGCM(block)
	if err != nil {
		m.initErr = err
		return m
	}
	m.session = base64.RawURLEncoding.EncodeToString(session)
	return m
}

func canonicalArgumentDigest(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value interface{}
	if err := decoder.Decode(&value); err != nil {
		return "", err
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return "", err
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(canonical)
	return hex.EncodeToString(digest[:]), nil
}

func confirmationArguments(call ConfirmationCall) json.RawMessage {
	var params struct {
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(call.Params, &params) == nil && len(params.Arguments) > 0 {
		return params.Arguments
	}
	return call.Arguments
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra interface{}
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("more than one JSON value")
		}
		return err
	}
	return nil
}

func confirmationRequest(message string, explicitMode bool) elicitRequest {
	request := elicitRequest{
		Message: message,
		RequestedSchema: map[string]interface{}{
			"type":                 "object",
			"required":             []string{confirmInputID},
			"additionalProperties": false,
			"properties": map[string]interface{}{
				confirmInputID: map[string]interface{}{"type": "boolean", "title": "Confirm"},
			},
		},
	}
	if explicitMode {
		request.Mode = "form"
	}
	return request
}

func (m *confirmationManager) seal(call ConfirmationCall, prompt Prompt) (string, error) {
	if m.initErr != nil || m.aead == nil {
		return "", confirmError(confirmCodeInternal, "confirmation state protection is unavailable")
	}
	digest, err := canonicalArgumentDigest(confirmationArguments(call))
	if err != nil {
		return "", confirmError(confirmCodeStateInvalid, "tool arguments are not one valid JSON value")
	}
	nonce := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", confirmError(confirmCodeInternal, "could not mint confirmation state")
	}
	now := m.now()
	state := sealedConfirmation{
		Version:         1,
		Session:         m.session,
		Tool:            call.Tool,
		ArgumentsSHA256: digest,
		Binding:         base64.RawURLEncoding.EncodeToString(prompt.Binding),
		ExpiresAt:       now.Add(confirmStateTTL).Unix(),
		Nonce:           base64.RawURLEncoding.EncodeToString(nonce),
	}
	plain, err := json.Marshal(state)
	if err != nil {
		return "", confirmError(confirmCodeInternal, "could not encode confirmation state")
	}
	iv := make([]byte, m.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, iv); err != nil {
		return "", confirmError(confirmCodeInternal, "could not mint confirmation state")
	}
	sealed := m.aead.Seal(nil, iv, plain, []byte("peer-mcp-confirm/v1"))
	token := base64.RawURLEncoding.EncodeToString(append(iv, sealed...))
	m.mu.Lock()
	for key, expiry := range m.issued {
		if expiry <= now.Unix() {
			delete(m.issued, key)
		}
	}
	m.issued[state.Nonce] = state.ExpiresAt
	m.mu.Unlock()
	return token, nil
}

func (m *confirmationManager) inspect(call ConfirmationCall, token string) (sealedConfirmation, error) {
	var state sealedConfirmation
	if m.initErr != nil || m.aead == nil {
		return state, confirmError(confirmCodeInternal, "confirmation state protection is unavailable")
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) <= m.aead.NonceSize() {
		return state, confirmError(confirmCodeStateInvalid, "requestState could not be authenticated")
	}
	iv, ciphertext := raw[:m.aead.NonceSize()], raw[m.aead.NonceSize():]
	plain, err := m.aead.Open(nil, iv, ciphertext, []byte("peer-mcp-confirm/v1"))
	if err != nil || json.Unmarshal(plain, &state) != nil || state.Version != 1 || state.Nonce == "" {
		return sealedConfirmation{}, confirmError(confirmCodeStateInvalid, "requestState could not be authenticated")
	}
	if state.Session != m.session || state.Tool != call.Tool {
		return sealedConfirmation{}, confirmError(confirmCodeStateInvalid, "requestState belongs to another session or tool")
	}
	if m.now().Unix() >= state.ExpiresAt {
		m.forget(state.Nonce)
		return sealedConfirmation{}, confirmError(confirmCodeExpired, "requestState has expired")
	}
	digest, err := canonicalArgumentDigest(confirmationArguments(call))
	if err != nil || digest != state.ArgumentsSHA256 {
		return sealedConfirmation{}, confirmError(confirmCodeArgumentsMismatch, "tool arguments changed after confirmation was requested")
	}
	m.mu.Lock()
	_, issued := m.issued[state.Nonce]
	m.mu.Unlock()
	if !issued {
		return sealedConfirmation{}, confirmError(confirmCodeReplay, "requestState has already been used")
	}
	return state, nil
}

func (m *confirmationManager) open(call ConfirmationCall, prompt Prompt, token string) (sealedConfirmation, error) {
	state, err := m.inspect(call, token)
	if err != nil {
		return sealedConfirmation{}, err
	}
	binding := base64.RawURLEncoding.EncodeToString(prompt.Binding)
	if binding != state.Binding {
		return sealedConfirmation{}, confirmError(confirmCodeBindingMismatch, "the action binding changed after confirmation was requested")
	}
	m.mu.Lock()
	_, issued := m.issued[state.Nonce]
	if issued {
		delete(m.issued, state.Nonce)
	}
	m.mu.Unlock()
	if !issued {
		return sealedConfirmation{}, confirmError(confirmCodeReplay, "requestState has already been used")
	}
	return state, nil
}

func (m *confirmationManager) forget(nonce string) {
	m.mu.Lock()
	delete(m.issued, nonce)
	m.mu.Unlock()
}

func decisionFromElicitation(result elicitResult) (Decision, error) {
	switch result.Action {
	case DecisionDecline, DecisionCancel:
		return Decision{Action: result.Action}, nil
	case DecisionAccept:
		var confirmed bool
		raw, ok := result.Content[confirmInputID]
		if !ok || json.Unmarshal(raw, &confirmed) != nil {
			return Decision{}, confirmError(confirmCodeResponseInvalid, "accepted confirmation omitted its boolean confirm field")
		}
		if !confirmed {
			return Decision{Action: DecisionDecline}, nil
		}
		return Decision{Action: DecisionAccept}, nil
	default:
		return Decision{}, confirmError(confirmCodeResponseInvalid, "elicitation action must be accept, decline or cancel")
	}
}

func modernFormElicitationCapable(params json.RawMessage) bool {
	var envelope struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	if json.Unmarshal(params, &envelope) != nil {
		return false
	}
	return formElicitationCapable(envelope.Meta[metaClientCapabilities])
}

func formElicitationCapable(raw json.RawMessage) bool {
	var capabilities map[string]json.RawMessage
	if json.Unmarshal(raw, &capabilities) != nil {
		return false
	}
	raw, ok := capabilities["elicitation"]
	if !ok {
		return false
	}
	var modes map[string]json.RawMessage
	if json.Unmarshal(raw, &modes) != nil {
		return false
	}
	if len(modes) == 0 {
		return true
	}
	_, ok = modes["form"]
	return ok
}

func (s *Server) Confirm(ctx context.Context, call ConfirmationCall, prompt Prompt, options ...confirmOption) (Decision, error) {
	if strings.TrimSpace(call.Tool) == "" || strings.TrimSpace(prompt.Message) == "" {
		return Decision{}, confirmError(confirmCodeInternal, "confirmation requires a tool name and message")
	}
	if call.Era == eraModern {
		capable := modernFormElicitationCapable(call.Params)
		for _, option := range options {
			if option.probeWithoutElicitationCapability && call.Tool == peerConfirmProbeTool.Name {
				capable = true
			}
		}
		if !capable {
			return Decision{}, confirmError(confirmCodeUnavailable, ErrElicitationUnavailable.Error())
		}
		return s.confirmModern(call, prompt)
	}
	return s.confirmLegacy(ctx, prompt)
}

func (s *Server) confirmModern(call ConfirmationCall, prompt Prompt) (Decision, error) {
	var continuation struct {
		InputResponses map[string]elicitResult `json:"inputResponses"`
		RequestState   string                  `json:"requestState"`
	}
	if err := json.Unmarshal(call.Params, &continuation); err != nil {
		return Decision{}, confirmError(confirmCodeStateInvalid, "continuation fields are invalid")
	}
	if continuation.RequestState == "" && len(continuation.InputResponses) == 0 {
		state, err := s.confirm.seal(call, prompt)
		if err != nil {
			return Decision{}, err
		}
		return Decision{Action: DecisionInputRequired, Interim: &inputRequiredResult{
			ResultType:    resultTypeInputRequired,
			InputRequests: map[string]elicitRequest{confirmInputID: confirmationRequest(prompt.Message, true)},
			RequestState:  state,
		}}, nil
	}
	if continuation.RequestState == "" || len(continuation.InputResponses) != 1 {
		return Decision{}, confirmError(confirmCodeStateInvalid, "requestState and one matching input response are required")
	}
	if _, err := s.confirm.open(call, prompt, continuation.RequestState); err != nil {
		return Decision{}, err
	}
	result, ok := continuation.InputResponses[confirmInputID]
	if !ok {
		return Decision{}, confirmError(confirmCodeResponseInvalid, "inputResponses omitted the requested confirmation")
	}
	return decisionFromElicitation(result)
}

func (s *Server) confirmLegacy(ctx context.Context, prompt Prompt) (Decision, error) {
	s.mu.Lock()
	capable := s.legacyElicitation
	version := s.legacyVersion
	s.mu.Unlock()
	if !capable {
		return Decision{}, confirmError(confirmCodeUnavailable, ErrElicitationUnavailable.Error())
	}
	id, pending := s.registerPending(pendingElicitation)
	s.writeRequest(id, "elicitation/create", confirmationRequest(prompt.Message, version != versionLegacy))
	timer := time.NewTimer(s.confirm.legacyTimeout)
	defer timer.Stop()
	select {
	case response := <-pending.response:
		if response.err != nil || len(response.result) == 0 {
			return Decision{}, confirmError(confirmCodeResponseInvalid, "host refused or malformed elicitation/create")
		}
		var result elicitResult
		if json.Unmarshal(response.result, &result) != nil {
			return Decision{}, confirmError(confirmCodeResponseInvalid, "host returned an invalid elicitation result")
		}
		return decisionFromElicitation(result)
	case <-ctx.Done():
		s.cancelLegacyElicitation(id, pending, "confirmation context cancelled")
		return Decision{}, confirmError(confirmCodeCancelled, "confirmation was cancelled")
	case <-timer.C:
		s.cancelLegacyElicitation(id, pending, "confirmation timed out")
		return Decision{}, confirmError(confirmCodeTimeout, "host did not answer elicitation/create before the timeout")
	}
}

func (s *Server) cancelLegacyElicitation(id json.RawMessage, pending *pendingRequest, reason string) {
	if s.removePending(id, pending) {
		s.writeNotification("notifications/cancelled", map[string]interface{}{"requestId": id, "reason": reason})
	}
}

var peerConfirmProbeTool = tool{
	Name:        "peer_confirm_probe",
	Title:       "Probe MCP confirmation",
	Description: "Ask the host one harmless yes/no question and report its elicitation decision. This experimental probe changes no repository or engagement state.",
	Annotations: map[string]bool{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": false, "openWorldHint": false},
	Meta:        map[string]interface{}{"anthropic/requiresUserInteraction": true},
	InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}, "additionalProperties": false},
	OutputSchema: map[string]interface{}{
		"type":     "object",
		"required": []string{"decision"},
		"properties": map[string]interface{}{
			"decision": map[string]interface{}{"type": "string", "enum": []string{string(DecisionAccept), string(DecisionDecline), string(DecisionCancel)}},
		},
		"additionalProperties": false,
	},
}

func (s *Server) confirmProbeListed() bool {
	return s.experimental() && strings.TrimSpace(s.cfg.Getenv(confirmProbeEnv)) == "1"
}

func (s *Server) callConfirmProbe(ctx context.Context, raw, params json.RawMessage, era requestEra) interface{} {
	if !s.confirmProbeListed() {
		return errorResult("peer_confirm_probe: not enabled on this server; it requires PEER_MCP_EXPERIMENTAL=1 and PEER_MCP_CONFIRM_PROBE=1")
	}
	var args struct{}
	if err := decodeStrict(raw, &args); err != nil {
		return errorResult(fmt.Sprintf("peer_confirm_probe: invalid arguments: %v", err))
	}
	decision, err := s.Confirm(ctx, ConfirmationCall{Tool: peerConfirmProbeTool.Name, Arguments: raw, Params: params, Era: era}, Prompt{
		Message: "MCP confirmation probe: confirm that this host can render and answer a yes/no request.",
		Binding: []byte("peer-confirm-probe/v1"),
	}, allowProbeWithoutElicitationCapability)
	if err != nil {
		return errorResult("peer_confirm_probe: " + err.Error())
	}
	if decision.Interim != nil {
		return decision.Interim
	}
	text := "peer_confirm_probe: host returned " + string(decision.Action) + "."
	return &toolResult{
		Content:           []contentBlock{{Type: "text", Text: text}},
		StructuredContent: map[string]interface{}{"decision": decision.Action},
	}
}
