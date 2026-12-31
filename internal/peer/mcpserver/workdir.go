package mcpserver

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/reporoot"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

const workdirArg = "workdir"

var workdirTools = map[string]bool{
	peerAskTool.Name:    true,
	peerStatusTool.Name: true,
	peerAckTool.Name:    true,
	peerResultTool.Name: true,
	peerSteerTool.Name:  true,
	peerJudgeTool.Name:  true,
	peerAccessTool.Name: true,
}

type cliDirKey struct{}

// CLIDir is the folder a re-entered CLI verb must run in for this call, or ""
// for the server's own cwd. Config.RunCLI implementations read it from ctx.
func CLIDir(ctx context.Context) string {
	dir, _ := ctx.Value(cliDirKey{}).(string)
	return dir
}

func withCLIDir(ctx context.Context, dir string) context.Context {
	if dir == "" {
		return ctx
	}
	return context.WithValue(ctx, cliDirKey{}, dir)
}

func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") && !(runtime.GOOS == "windows" && strings.HasPrefix(p, `~\`)) {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	return filepath.Join(home, p[2:])
}

func canonicalDir(p string) (string, error) {
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("%q is not an absolute path", p)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Clean(p))
	if err != nil {
		return "", fmt.Errorf("%q does not exist", p)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%q is not a directory", p)
	}
	return resolved, nil
}

// within reports whether child is parent or a folder below it. Both must be
// canonical. filepath.Rel compares case-insensitively on Windows.
func within(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

func sameProject(a, b string) bool { return within(a, b) || within(b, a) }

func clipRoots(roots, allow []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, r := range roots {
		for _, a := range allow {
			if within(r, a) {
				add(r)
			} else if within(a, r) {
				add(a)
			}
		}
	}
	return out
}

func listDirs(dirs []string) string {
	if len(dirs) == 0 {
		return "(none)"
	}
	return strings.Join(dirs, ", ")
}

func selectWorkdir(allow, roots []string, requested string, era requestEra) (string, error) {
	if len(allow) == 0 {
		if requested != "" {
			return "", errors.New(`"workdir" is available only when peer mcp-serve is started with --allow-workdir <dir>; this server uses its own folder`)
		}
		return "", nil
	}
	var asked string
	if requested != "" {
		dir, err := canonicalDir(expandHome(requested))
		if err != nil {
			return "", fmt.Errorf("workdir %v", err)
		}
		asked = dir
	}
	if asked != "" {
		for _, a := range allow {
			if within(asked, a) {
				return asked, nil
			}
		}
		return "", fmt.Errorf("workdir %q is outside the allowed folders; choose one of: %s", requested, listDirs(allow))
	}
	if len(allow) == 1 {
		return allow[0], nil
	}
	if era == eraLegacy && len(roots) > 0 {
		clipped := clipRoots(roots, allow)
		if len(clipped) == 0 {
			return "", fmt.Errorf("none of the host's folders (%s) is inside an allowed folder (%s); add one with --allow-workdir or pass \"workdir\" as one of: %s", listDirs(roots), listDirs(allow), listDirs(allow))
		}
		return clipped[0], nil
	}
	return "", fmt.Errorf(`several project folders are allowed; pass "workdir" as one of: %s`, listDirs(allow))
}

func (s *Server) canonicalAllowlist() []string {
	var out []string
	for _, dir := range s.cfg.AllowWorkdirs {
		c, err := canonicalDir(dir)
		if err != nil {
			fmt.Fprintf(s.cfg.Stderr, "peer mcp-serve: --allow-workdir %v; skipped\n", err)
			continue
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

func (s *Server) takeWorkdir(name string, raw json.RawMessage, era requestEra) (json.RawMessage, string, error) {
	requested := ""
	id := ""
	if len(raw) > 0 && workdirTools[name] {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) == nil {
			if value, ok := fields[workdirArg]; ok {
				if err := json.Unmarshal(value, &requested); err != nil || strings.TrimSpace(requested) == "" {
					return nil, "", errors.New(`"workdir" must be a non-empty absolute path`)
				}
				delete(fields, workdirArg)
				rest, err := json.Marshal(fields)
				if err != nil {
					return nil, "", err
				}
				raw = rest
			}
			if value, ok := fields["id"]; ok {
				_ = json.Unmarshal(value, &id)
			}
		}
	}
	if !workdirTools[name] {
		return raw, "", nil
	}
	s.mu.Lock()
	hasAllowlist := len(s.allow) > 0
	s.mu.Unlock()
	if id != "" && hasAllowlist {
		if requested == "" {
			resolved, err := s.resolveProjectForID(id)
			if err != nil {
				return nil, "", err
			}
			return raw, resolved, worktree.CheckCaller(context.Background(), cmp.Or(resolved, "."))
		}
		if asked, err := canonicalDir(expandHome(requested)); err == nil {
			if recorded, ok := s.projectForEngagement(id); ok && !sameProject(recorded, asked) {
				return nil, "", fmt.Errorf("engagement %s belongs to a different project (%s); this call asked for %s", id, recorded, asked)
			}
		}
	}
	s.mu.Lock()
	roots := append([]string(nil), s.roots...)
	s.mu.Unlock()
	dir, err := selectWorkdir(s.allow, roots, requested, era)
	if err == nil {
		err = worktree.CheckCaller(context.Background(), cmp.Or(dir, "."))
	}
	return raw, dir, err
}

func (s *Server) workdirProperty() map[string]interface{} {
	return map[string]interface{}{
		"type":        "string",
		"description": "Absolute path of the project folder this call is about, inside one of: " + listDirs(s.allow) + ". Optional when only one is allowed. Pass the same value to peer_status, peer_result, peer_ack, peer_steer and peer_judge as to the peer_ask that started the engagement.",
	}
}

func (s *Server) withWorkdir(t tool) tool {
	if len(s.allow) == 0 || !workdirTools[t.Name] {
		return t
	}
	schema, ok := t.InputSchema.(map[string]interface{})
	if !ok {
		return t
	}
	copied := map[string]interface{}{}
	for k, v := range schema {
		copied[k] = v
	}
	props := map[string]interface{}{}
	if old, ok := schema["properties"].(map[string]interface{}); ok {
		for k, v := range old {
			props[k] = v
		}
	}
	props[workdirArg] = s.workdirProperty()
	copied["properties"] = props
	t.InputSchema = copied
	return t
}

func (s *Server) noteLegacyRoots(params json.RawMessage) {
	var p struct {
		Capabilities struct {
			Roots json.RawMessage `json:"roots"`
		} `json:"capabilities"`
	}
	capable := json.Unmarshal(params, &p) == nil && len(p.Capabilities.Roots) > 0 && string(p.Capabilities.Roots) != "null"
	s.mu.Lock()
	s.rootsCapable = capable
	s.mu.Unlock()
}

func (s *Server) noteLegacyElicitation(params json.RawMessage) {
	var p struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	capable := false
	if json.Unmarshal(params, &p) == nil {
		if raw, err := json.Marshal(p.Capabilities); err == nil {
			capable = formElicitationCapable(raw)
		}
	}
	s.mu.Lock()
	s.legacyElicitation = capable
	s.legacyVersion = negotiate(params)
	s.mu.Unlock()
}

type pendingRequestKind int

const (
	pendingRoots pendingRequestKind = iota
	pendingElicitation
)

type clientResponse struct {
	result json.RawMessage
	err    *rpcError
}

type pendingRequest struct {
	kind     pendingRequestKind
	response chan clientResponse
}

func (s *Server) registerPending(kind pendingRequestKind) (json.RawMessage, *pendingRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requestSeq++
	prefix := "peer-roots"
	if kind == pendingElicitation {
		prefix = "peer-elicit"
	}
	id := fmt.Sprintf("%s-%d", prefix, s.requestSeq)
	raw, _ := json.Marshal(id)
	pending := &pendingRequest{kind: kind, response: make(chan clientResponse, 1)}
	if s.inputClosed {
		pending.response <- clientResponse{err: &rpcError{Code: -32000, Message: "client closed its input"}}
		return raw, pending
	}
	s.pending[idKey(raw)] = pending
	return raw, pending
}

func (s *Server) failPendingAfterEOF() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inputClosed = true
	for key, pending := range s.pending {
		delete(s.pending, key)
		pending.response <- clientResponse{err: &rpcError{Code: -32000, Message: "client closed its input"}}
	}
}

func (s *Server) removePending(id json.RawMessage, pending *pendingRequest) bool {
	s.mu.Lock()
	removed := false
	if s.pending[idKey(id)] == pending {
		delete(s.pending, idKey(id))
		removed = true
	}
	s.mu.Unlock()
	return removed
}

func (s *Server) requestRoots() {
	s.mu.Lock()
	if !s.rootsCapable || len(s.allow) == 0 {
		s.mu.Unlock()
		return
	}
	for key, pending := range s.pending {
		if pending.kind == pendingRoots {
			delete(s.pending, key)
		}
	}
	s.requestSeq++
	id := fmt.Sprintf("peer-roots-%d", s.requestSeq)
	raw, _ := json.Marshal(id)
	s.pending[idKey(raw)] = &pendingRequest{kind: pendingRoots, response: make(chan clientResponse, 1)}
	s.mu.Unlock()
	s.writeRequest(raw, "roots/list", nil)
}

func (s *Server) writeRequest(id json.RawMessage, method string, params interface{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	request := map[string]interface{}{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		request["params"] = params
	}
	data, err := json.Marshal(request)
	if err != nil {
		return
	}
	data = append(data, '\n')
	if _, err := s.cfg.Stdout.Write(data); err != nil {
		fmt.Fprintf(s.cfg.Stderr, "mcpserver: write request: %v\n", err)
	}
}

func (s *Server) handleResponse(line []byte) {
	var resp struct {
		ID     json.RawMessage `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *rpcError       `json:"error"`
	}
	if json.Unmarshal(line, &resp) != nil || len(resp.ID) == 0 {
		return
	}
	s.mu.Lock()
	pending := s.pending[idKey(resp.ID)]
	if pending == nil {
		s.mu.Unlock()
		return
	}
	delete(s.pending, idKey(resp.ID))
	s.mu.Unlock()
	if pending.kind == pendingElicitation {
		pending.response <- clientResponse{result: resp.Result, err: resp.Error}
		return
	}
	s.applyRootsResponse(resp.Result, resp.Error)
}

func (s *Server) applyRootsResponse(raw json.RawMessage, responseErr *rpcError) {
	var result struct {
		Roots []struct {
			URI string `json:"uri"`
		} `json:"roots"`
	}
	if responseErr != nil || len(raw) == 0 || json.Unmarshal(raw, &result) != nil {
		fmt.Fprintf(s.cfg.Stderr, "peer mcp-serve: roots/list failed; using workdir and the allowlist instead\n")
		s.mu.Lock()
		s.roots = nil
		s.mu.Unlock()
		return
	}
	var roots []string
	for _, r := range result.Roots {
		p, ok := fileURIPath(r.URI)
		if !ok {
			continue
		}
		if c, err := canonicalDir(p); err == nil {
			roots = append(roots, c)
		}
	}
	s.mu.Lock()
	s.roots = roots
	s.mu.Unlock()
}

func fileURIPath(uri string) (string, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") {
		return "", false
	}
	p := u.Path
	if runtime.GOOS == "windows" {
		// file:///C:/x parses to "/C:/x".
		if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		p = filepath.FromSlash(p)
	}
	return p, p != ""
}

func (s *Server) freezeAttachments(paths []string, dir string) ([]engage.FrozenAttachment, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	base := dir
	if base == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		base = wd
	}
	expanded := make([]string, len(paths))
	for i, p := range paths {
		expanded[i] = expandHome(p)
	}
	workspace := reporoot.Resolver{Getwd: func() (string, error) { return base, nil }}.Resolve()
	if len(s.allow) > 0 {
		workspace = ""
		for _, a := range s.allow {
			if within(base, a) && len(a) > len(workspace) {
				workspace = a
			}
		}
		if workspace == "" {
			return nil, fmt.Errorf("folder %q is outside the allowed folders", base)
		}
	}
	frozen, err := engage.FreezeAttachments(expanded, base, workspace)
	var missing engage.AttachmentNotFound
	if errors.As(err, &missing) && missing.Index >= 1 && missing.Index <= len(paths) {
		missing.Path = paths[missing.Index-1]
		return nil, missing
	}
	var outside engage.AttachmentOutsideWorkspace
	if errors.As(err, &outside) && outside.Index >= 1 && outside.Index <= len(paths) {
		outside.Path = paths[outside.Index-1]
		outside.MCP = true
		return nil, outside
	}
	return frozen, err
}

func (s *Server) bindEngagementProject(id, dir string) error {
	return s.bindEngagementProjects([]string{id}, dir)
}

func (s *Server) bindEngagementProjects(ids []string, dir string) error {
	if dir == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		if existing, known := s.engagementProject[id]; known && !sameProject(existing, dir) {
			return fmt.Errorf("engagement %s is already bound to a different project (%s); refusing to rebind it to %s", id, existing, dir)
		}
	}
	for _, id := range ids {
		if _, known := s.engagementProject[id]; id != "" && !known {
			s.engagementProject[id] = dir
		}
	}
	return nil
}

func (s *Server) projectForEngagement(id string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, ok := s.engagementProject[id]
	return dir, ok
}

func statusRowsContainEngagement(structured map[string]interface{}, id string) bool {
	return statusRowForID(structured, id) != nil
}

func statusRowForID(structured map[string]any, id string) map[string]any {
	rows, _ := structured["rows"].([]any)
	for _, r := range rows {
		row, _ := r.(map[string]any)
		if row["engagement_id"] == id {
			return row
		}
	}
	return nil
}

func recordedVoiceIDs(parent string, raw any) []string {
	ids := []string{parent}
	voices, _ := raw.([]any)
	for _, entry := range voices {
		voice, _ := entry.(map[string]any)
		id, _ := voice["engagement_id"].(string)
		switch voice["state"] {
		case "minting", "invoking", "idle", "error", "retired":
			if resultread.ValidID(id) && id != parent {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func (s *Server) bindExplicitRead(name string, raw json.RawMessage, dir string, res *toolResult) error {
	if dir == "" || res == nil {
		return nil
	}
	structured, ok := res.StructuredContent.(map[string]interface{})
	if !ok || (res.IsError && !verifiedCaptureReport(structured)) {
		return nil
	}
	var args struct {
		ID      string `json:"id"`
		Workdir string `json:"workdir"`
	}
	if json.Unmarshal(raw, &args) != nil || args.ID == "" || args.Workdir == "" {
		return nil
	}
	switch name {
	case peerStatusTool.Name:
		if row := statusRowForID(structured, args.ID); row != nil {
			var voices any
			if panel, ok := row["panel"].(map[string]any); ok {
				voices = panel["voices"]
			} else if hire, ok := row["hire_parent"].(map[string]any); ok {
				voices = hire["voice_detail"]
			}
			return s.bindEngagementProjects(recordedVoiceIDs(args.ID, voices), dir)
		}
	case peerResultTool.Name, peerSteerTool.Name, peerAckTool.Name:
		if structured["engagement_id"] == args.ID {
			if name == peerResultTool.Name && structured["kind"] == "metadata_overview" {
				return s.bindEngagementProjects(recordedVoiceIDs(args.ID, structured["slots"]), dir)
			}
			return s.bindEngagementProject(args.ID, dir)
		}
		if parent, ids := panelIDs(structured); parent == args.ID {
			return s.bindEngagementProjects(append([]string{parent}, ids...), dir)
		}
	}
	return nil
}

func (s *Server) projectsRecording(id string, dirs []string) []string {
	var found []string
	for _, dir := range dirs {
		if slices.ContainsFunc(found, func(f string) bool { return sameProject(f, dir) }) {
			continue
		}
		out, _, runErr := s.cfg.RunCLI(withCLIDir(context.Background(), dir), []string{"status", "--json", id})
		structured, decodeErr := decodeCLIJSON(out)
		if runErr == nil && decodeErr == nil && statusRowsContainEngagement(structured, id) {
			found = append(found, dir)
		}
	}
	return found
}

func (s *Server) resolveProjectForID(id string) (string, error) {
	if dir, ok := s.projectForEngagement(id); ok {
		return dir, nil
	}
	s.mu.Lock()
	allow := append([]string(nil), s.allow...)
	roots := clipRoots(s.roots, allow)
	s.mu.Unlock()
	if len(allow) == 0 {
		return "", nil
	}
	if len(allow) == 1 {
		return allow[0], nil
	}
	if s.cfg.RunCLI == nil {
		return "", fmt.Errorf("engagement %s: CLI observation boundary unavailable", id)
	}
	found := s.projectsRecording(id, roots)
	if len(found) == 0 {
		found = s.projectsRecording(id, allow)
	}
	switch len(found) {
	case 1:
		if err := s.bindEngagementProject(id, found[0]); err != nil {
			return "", err
		}
		return found[0], nil
	case 0:
		return "", fmt.Errorf("engagement %s is not recorded in any allowed project (%s)", id, listDirs(allow))
	default:
		return "", fmt.Errorf("engagement %s is recorded in more than one allowed project (%s); pass \"workdir\" to choose", id, strings.Join(found, ", "))
	}
}

func (s *Server) reviewWorkdirAllowed(dir string) error {
	if len(s.allow) == 0 {
		return nil
	}
	root, err := (reporoot.Resolver{Getwd: func() (string, error) { return dir, nil }}).ResolveStrict()
	if err != nil {
		return fmt.Errorf("MCP review requires the resolved workdir to be in a Git repository whose toplevel is inside an allowed workdir: %w", err)
	}
	for _, allowed := range s.allow {
		if within(root, allowed) {
			return nil
		}
	}
	return fmt.Errorf("MCP review requires the resolved workdir's Git repository root %q to be inside an allowed workdir; allowed folders: %s", root, listDirs(s.allow))
}
