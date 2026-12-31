package gemini

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/authloc"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/sitepipe"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

const (
	settingsRelPath = ".gemini/antigravity-cli/settings.json"
	// oauthTokenRelPath carried the login through agy 1.3.x; 1.5.x keeps it
	// in the darwin login keychain instead (keychainsRelDir).
	oauthTokenRelPath = ".gemini/antigravity-cli/antigravity-oauth-token"
	// mcpRegistryRelPath must be absent: otherwise agy can inherit remote tools.
	mcpRegistryRelPath = ".gemini/config/mcp_config.json"
	projectsRelDir     = ".gemini/config/projects"
	hooksRelPath       = ".gemini/config/hooks.json"
	markerRelDir       = ".antigravitycli"
	agentsRelDir       = ".agents/agents"
	keychainsRelDir    = "Library/Keychains"
)

type fenceMode int

const (
	fenceReadOnly fenceMode = iota
	fenceWorkspaceWrite
)

type scopedHome struct {
	followUp   bool
	agentsLink driver.AgentsLink
	agentsRoot *os.Root
	agentsRel  string
	Root       string
	Mode       fenceMode
	web        bool
	Workspace  string
	// addDir is set in every mode; Workspace only when the seat may write.
	addDir          string
	markerName      string
	AgentID         string
	AgentDir        string
	AgentPath       string
	TmpDir          string
	TokenLink       linkMethod
	KeychainLinked  bool
	MarkerLink      linkMethod
	cleanup         func()
	hidden, signIns []string
	job, walled     bool
	fileRule        string
	started         bool
	// agy uses either proxy variable, so only its shells hear of sitesURL.
	proxyURL, sitesURL, goModules, shellStart string
	shellProxy                                *agySandboxProxy
}

func (s *scopedHome) writeSettings() error {
	blob, err := json.MarshalIndent(s.settings(s.addDir), "", "  ")
	if err != nil {
		return fmt.Errorf("gemini: marshal agy settings: %w", err)
	}
	if err := os.WriteFile(filepath.Join(s.Root, settingsRelPath), blob, 0o600); err != nil {
		return fmt.Errorf("gemini: write agy settings: %w", err)
	}
	return nil
}

func (s *scopedHome) settings(workspace string) agySettings {
	want := settingsFor(s.Mode, workspace)
	if s.job {
		want.EnableTerminalSandbox, want.ToolPermission = false, "request-review"
		want.Permissions.Allow = []string{jobCommandRule}
	}
	if s.walled {
		want.Permissions.Allow = append(want.Permissions.Allow, anyReadRule)
		for _, p := range s.signIns {
			want.Permissions.Deny = append(want.Permissions.Deny, "read_file("+p+")")
		}
	}
	if s.fileRule != "" {
		want.Permissions.Allow = append(want.Permissions.Allow, s.fileRule)
	}
	for _, p := range s.hidden {
		want.Permissions.Deny = append(want.Permissions.Deny, "read_file("+p+")")
	}
	want.SandboxProxy = s.shellProxy
	return want
}

func newScopedHome(mode fenceMode, realHome, workspace string) (*scopedHome, error) {
	return newScopedHomeForVersion(mode, realHome, workspace, agyVersionMeasured)
}

func newScopedHomeForVersion(mode fenceMode, realHome, workspace, agyVersion string) (*scopedHome, error) {
	return newScopedHomeForTurn(mode, realHome, workspace, agyVersion, false, driver.AgentsLink{})
}

func newScopedHomeForTurn(mode fenceMode, realHome, workspace, agyVersion string, followUp bool, agentsLink driver.AgentsLink) (*scopedHome, error) {
	homes, err := hidden.PrivateHomes()
	if err != nil {
		return nil, fmt.Errorf("gemini: %w", err)
	}
	home, err := outerfence.NewScopedHomeAt(homes, scopedHomePrefix, pidAlive)
	if err != nil {
		return nil, fmt.Errorf("gemini: create scoped HOME: %w", err)
	}
	sh := &scopedHome{Root: home.Root, Mode: mode, addDir: workspace, cleanup: home.Close, followUp: followUp, agentsLink: agentsLink}
	if mode == fenceWorkspaceWrite {
		sh.Workspace = workspace
	}

	cfgPath := filepath.Join(sh.Root, settingsRelPath)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		sh.Close()
		return nil, fmt.Errorf("gemini: create scoped HOME config dir: %w", err)
	}
	blob, err := json.MarshalIndent(settingsFor(mode, workspace), "", "  ")
	if err != nil {
		sh.Close()
		return nil, fmt.Errorf("gemini: marshal agy settings: %w", err)
	}
	if err := os.WriteFile(cfgPath, blob, 0o600); err != nil {
		sh.Close()
		return nil, fmt.Errorf("gemini: write agy settings: %w", err)
	}

	if err := sh.linkAuthFiles(realHome, agyVersion); err != nil {
		sh.Close()
		return nil, err
	}
	if tmpdirPlatform == "darwin" {
		if err := sh.linkKeychains(realHome); err != nil {
			sh.Close()
			return nil, err
		}
	}

	if sh.Workspace != "" {
		if err := sh.writeProject(); err != nil {
			sh.Close()
			return nil, err
		}
	}

	if omissionAgentShipped {
		if err := sh.writeAgent(workspace); err != nil {
			sh.Close()
			return nil, err
		}
	}
	if err := sh.setLinuxTmpDir(tmpdirPlatform); err != nil {
		sh.Close()
		return nil, err
	}
	if err := sh.setWindowsTempDir(tmpdirPlatform); err != nil {
		sh.Close()
		return nil, err
	}
	return sh, nil
}

func (s *scopedHome) linkAuthFiles(realHome, agyVersion string) error {
	for _, location := range authloc.LinkedFiles(authloc.SeatGemini, tmpdirPlatform, agyVersion) {
		rel := location.Path
		src := filepath.Join(realHome, filepath.FromSlash(rel))
		info, err := os.Stat(src)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("gemini: inspect auth file %q: %w", rel, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("gemini: auth path %q is not a regular file", rel)
		}

		dst := filepath.Join(s.Root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return fmt.Errorf("gemini: create scoped auth directory for %q: %w", rel, err)
		}
		var method linkMethod
		switch location.Staging {
		case authloc.Link:
			method, err = linkOnly(src, dst)
		case authloc.LinkOrCopy:
			method, err = linkOrCopy(src, dst)
		default:
			return fmt.Errorf("gemini: unsupported auth staging %q for %q", location.Staging, rel)
		}
		if err != nil {
			return fmt.Errorf("gemini: stage auth file %q: %w", rel, err)
		}
		if rel == oauthTokenRelPath {
			s.TokenLink = method
		}
	}
	return nil
}

func (s *scopedHome) linkKeychains(realHome string) error {
	src := filepath.Join(realHome, keychainsRelDir)
	if fi, err := os.Stat(src); err != nil || !fi.IsDir() {
		return nil
	}
	dst := filepath.Join(s.Root, keychainsRelDir)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return fmt.Errorf("gemini: create scoped HOME Library: %w", err)
	}
	if err := os.Symlink(src, dst); err != nil {
		return fmt.Errorf("gemini: link the login keychain into the scoped HOME: %w", err)
	}
	s.KeychainLinked = true
	return nil
}

func (s *scopedHome) setWindowsTempDir(goos string) error {
	if goos != "windows" {
		return nil
	}
	dir := filepath.Join(s.Root, "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("gemini: create scoped TEMP: %w", err)
	}
	s.TmpDir = dir
	return nil
}

var windowsTempVars = []string{"TEMP", "TMP"}

func verifyWindowsTempDir(env []string, sh *scopedHome, goos string) fenceVerdict {
	if goos != "windows" {
		return fenceVerdict{Verified: true}
	}
	for _, v := range windowsTempVars {
		var got []string
		for _, kv := range env {
			if name, val, ok := strings.Cut(kv, "="); ok && strings.EqualFold(name, v) {
				got = append(got, val)
			}
		}
		if sh.TmpDir == "" || len(got) != 1 || got[0] != sh.TmpDir {
			return fenceVerdict{Reason: fmt.Sprintf("on windows agy's shell can write %%%s%%; the spawn env carries %s=%v, want exactly %q", v, v, got, sh.TmpDir)}
		}
	}
	return fenceVerdict{Verified: true}
}

var tmpdirPlatform = runtime.GOOS

const peerTmpRelDir = ".peer-tmp"

// setLinuxTmpDir also runs on darwin, whose default $TMPDIR is denied.
func (s *scopedHome) setLinuxTmpDir(goos string) error {
	if goos != "linux" && goos != "darwin" {
		return nil
	}
	if s.Mode == fenceWorkspaceWrite && s.Workspace != "" {
		dir := filepath.Join(s.Workspace, peerTmpRelDir)
		if err := seatfile.MkdirAll(s.Workspace, peerTmpRelDir, 0o700); err != nil {
			return fmt.Errorf("gemini: create the worktree TMPDIR: %w", err)
		}
		s.TmpDir = dir
		for _, cacheRelDir := range []string{
			filepath.Join(peerTmpRelDir, "go-build"),
			filepath.Join(peerTmpRelDir, "go-tmp"),
		} {
			if err := seatfile.MkdirAll(s.Workspace, cacheRelDir, 0o700); err != nil {
				return fmt.Errorf("gemini: create worktree Go cache directory: %w", err)
			}
		}
		seatfile.ExcludeFromGit(s.Workspace, "/"+peerTmpRelDir+"/", "peer: hire's TMPDIR, Go caches, agy's and the seat's temp files")
		return nil
	}
	dir := filepath.Join(s.Root, "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("gemini: create scoped TMPDIR: %w", err)
	}
	s.TmpDir = dir
	return nil
}

var omissionAgentShipped = true

func (s *scopedHome) writeProject() error {
	id, err := newProjectID()
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(s.Workspace)
	if err != nil {
		return fmt.Errorf("gemini: resolve workspace for agy project: %w", err)
	}
	s.Workspace = abs

	proj := agyProject{
		ID:   id,
		Name: abs,
		ProjectResources: agyProjectResources{Resources: []agyResource{{
			GitFolder: agyGitFolder{FolderURI: "file://" + abs, AllowWrite: true},
		}}},
		PermissionGrants: agyPermissionGrants{Inner: agyPermissionGrantsInner{Allow: []string{}}},
	}
	blob, err := json.MarshalIndent(proj, "", "  ")
	if err != nil {
		return fmt.Errorf("gemini: marshal agy project: %w", err)
	}
	regPath := filepath.Join(s.Root, projectsRelDir, id+".json")
	if err := os.MkdirAll(filepath.Dir(regPath), 0o700); err != nil {
		return fmt.Errorf("gemini: create agy project registry dir: %w", err)
	}
	if err := os.WriteFile(regPath, blob, 0o600); err != nil {
		return fmt.Errorf("gemini: write agy project: %w", err)
	}

	marker := filepath.Join(abs, markerRelDir, id+".json")
	staged := marker + ".tmp"
	for retries := 0; ; retries++ {
		err = seatfile.MkdirAll(abs, markerRelDir, 0o700)
		if err == nil {
			s.MarkerLink, err = linkOrCopy(regPath, staged)
		}
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) || retries >= 8 {
			return fmt.Errorf("gemini: create agy project marker: %w", err)
		}
	}
	if err := fsutil.RenameReplace(staged, marker); err != nil {
		_ = os.Remove(staged)
		return fmt.Errorf("gemini: publish agy project marker: %w", err)
	}
	s.markerName = id + ".json"

	excludeMarkerFromGit(abs)
	return nil
}

func excludeMarkerFromGit(workspace string) {
	seatfile.ExcludeFromGit(workspace, "/"+markerRelDir+"/", "peer: agy project marker, written per engagement")
}

func excludeAgentFromGit(workspace string) {
	seatfile.ExcludeFromGit(workspace, "/"+agentsRelDir+"/", "peer: agy capability-omission custom agent, written per engagement (omission)")
}

func toolsFor(mode fenceMode, web bool) []string {
	tools := toolsForMode(mode)
	if !web {
		return tools
	}
	if tmpdirPlatform == "windows" {
		tools = slices.DeleteFunc(tools, func(tool string) bool { return tool == "run_command" })
	}
	return append(tools, webSearchTool)
}

func toolsForMode(mode fenceMode) []string {
	if mode == fenceWorkspaceWrite {
		return []string{"read_file", "write_file", "run_command"}
	}
	return []string{"read_file"}
}

const agentDescription = "Driver-authored peer-fenced agent (omission): an explicit tools allowlist omits net-mediated tools (read_url_content, web_search) by construction, never by asking the model not to use them."

func wantAgentFrontmatter(mode fenceMode, id string) []byte { return agentText(mode, id, false) }

func agentText(mode fenceMode, id string, web bool) []byte {
	description := agentDescription
	if web {
		description = webAgentDescription
	}
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "name: %s\n", id)
	fmt.Fprintf(&b, "description: %s\n", strconv.Quote(description))
	b.WriteString("mainAgent: true\n")
	b.WriteString("excludeDefaultComponents: true\n")
	b.WriteString("tools:\n")
	for _, t := range toolsFor(mode, web) {
		fmt.Fprintf(&b, "  - %s\n", t)
	}
	b.WriteString("---\n\n")
	b.WriteString("# Peer-fenced agent\n\nYou have exactly the tools listed in this file's frontmatter and no others. If asked to use a tool not listed there, say so plainly rather than attempting it.\n")
	if tmpdirPlatform == "windows" {
		b.WriteString("\nRead files only inside your working folder. Opening a file anywhere else ends your whole turn and loses your answer, so name the path in your answer instead.\n")
	}
	return []byte(b.String())
}

func (s *scopedHome) writeAgent(workspace string) error {
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return fmt.Errorf("gemini: resolve workspace for agy custom agent: %w", err)
	}
	id, err := newProjectID()
	if err != nil {
		return fmt.Errorf("gemini: mint agy custom agent id: %w", err)
	}
	if err := s.openAgents(abs); err != nil {
		return fmt.Errorf("gemini: open the folder for agy's agent file: %w", err)
	}
	s.agentsRel = filepath.Join(s.agentsRel, id)
	if err := s.agentsRoot.MkdirAll(s.agentsRel, 0o700); err != nil {
		return fmt.Errorf("gemini: create agy custom agent dir: %w", err)
	}
	dir := filepath.Join(abs, agentsRelDir, id)
	s.AgentID, s.AgentDir, s.AgentPath = id, dir, filepath.Join(dir, "agent.md")
	if err := s.writeAgentFile(s.web); err != nil {
		return fmt.Errorf("gemini: write agy custom agent: %w", err)
	}
	excludeAgentFromGit(abs)
	return nil
}

func (s *scopedHome) openAgents(workspace string) (err error) {
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		return err
	}
	base := workspace
	s.agentsRel = agentsRelDir
	top, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return err
	}
	leadsOut := func(path string) bool {
		rel, err := filepath.Rel(top, path)
		return err != nil || !filepath.IsLocal(rel)
	}
	if s.followUp {
		for _, own := range []struct{ name, link string }{{filepath.Dir(agentsRelDir), s.agentsLink.Outer}, {agentsRelDir, s.agentsLink.Inner}} {
			target, _ := os.Readlink(filepath.Join(top, own.name))
			sameAsBase := target != "" && target == own.link
			if !filepath.IsAbs(target) {
				target = filepath.Join(top, filepath.Dir(own.name), target)
			}
			if sameAsBase && leadsOut(target) {
				base = target
				s.agentsRel, _ = filepath.Rel(own.name, agentsRelDir)
				break
			}
		}
	} else {
		for _, name := range []string{agentsRelDir, filepath.Dir(agentsRelDir)} {
			if real, err := filepath.EvalSymlinks(filepath.Join(top, name)); err == nil && leadsOut(real) {
				base = real
				s.agentsRel, _ = filepath.Rel(name, agentsRelDir)
				break
			}
		}
	}
	if s.agentsRoot, err = os.OpenRoot(base); err != nil {
		return err
	}
	if err = s.agentsRoot.MkdirAll(s.agentsRel, 0o700); err != nil {
		_ = s.agentsRoot.Close()
		s.agentsRoot = nil
		return fmt.Errorf("%w. If .agents, or a folder in it, is a link that leads out of the job's folder, remove it or start a new job", err)
	}
	return nil
}

func (s *scopedHome) writeAgentFile(web bool) error {
	staged, path := filepath.Join(s.agentsRel, ".agent.md.tmp"), filepath.Join(s.agentsRel, "agent.md")
	if err := s.agentsRoot.WriteFile(staged, agentText(s.Mode, s.AgentID, web), 0o600); err != nil {
		return err
	}
	return s.agentsRoot.Rename(staged, path)
}

func readSoleProject(root string) (agyProject, error) {
	entries, err := os.ReadDir(filepath.Join(root, projectsRelDir))
	if err != nil {
		return agyProject{}, err
	}
	var found []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			found = append(found, e.Name())
		}
	}
	if len(found) != 1 {
		return agyProject{}, fmt.Errorf("want exactly one agy project in the scoped HOME, found %d", len(found))
	}
	blob, err := os.ReadFile(filepath.Join(root, projectsRelDir, found[0]))
	if err != nil {
		return agyProject{}, err
	}
	var p agyProject
	if err := json.Unmarshal(blob, &p); err != nil {
		return agyProject{}, err
	}
	if len(p.ProjectResources.Resources) != 1 {
		return agyProject{}, fmt.Errorf("want exactly one project resource, found %d", len(p.ProjectResources.Resources))
	}
	return p, nil
}

func newProjectID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("gemini: mint agy project id: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

type agyProject struct {
	ID               string              `json:"id"`
	Name             string              `json:"name"`
	ProjectResources agyProjectResources `json:"projectResources"`
	PermissionGrants agyPermissionGrants `json:"permissionGrants"`
}

type agyProjectResources struct {
	Resources []agyResource `json:"resources"`
}

type agyResource struct {
	GitFolder agyGitFolder `json:"gitFolder"`
}

type agyGitFolder struct {
	FolderURI  string `json:"folderUri"`
	AllowWrite bool   `json:"allowWrite"`
}

type agyPermissionGrants struct {
	Inner agyPermissionGrantsInner `json:"permissionGrants"`
}

type agyPermissionGrantsInner struct {
	Allow []string `json:"allow"`
}

// Close removes the scoped HOME, and with it every artifact agy wrote into
// it — including the brain/<uuid>/ directory that is the ONLY place the
// seat's write_to_file calls can land. That is deliberate: those writes are
// contained precisely because the container is discarded.
func (s *scopedHome) Close() {
	if s == nil {
		return
	}
	if s.markerName != "" {
		if root, err := os.OpenRoot(s.Workspace); err == nil {
			_ = root.Remove(filepath.Join(markerRelDir, s.markerName))
			_ = root.Remove(markerRelDir)
			root.Close()
		}
	}
	if s.agentsRoot != nil {
		if s.AgentID != "" {
			_ = s.agentsRoot.RemoveAll(s.agentsRel)
			for dir := filepath.Dir(s.agentsRel); dir != "."; dir = filepath.Dir(dir) {
				if info, err := s.agentsRoot.Lstat(dir); err == nil && info.IsDir() {
					_ = s.agentsRoot.Remove(dir)
				}
			}
		}
		s.agentsRoot.Close()
		s.agentsRoot = nil
	}
	if s.Workspace != "" && s.TmpDir == filepath.Join(s.Workspace, peerTmpRelDir) {
		_ = os.RemoveAll(s.TmpDir)
	}
	if s.cleanup != nil {
		s.cleanup()
	}
}

var secretsAllowlist = []string{
	"PATH",
	"TMPDIR",
	"TMPPREFIX",
	"GOCACHE",
	"GOTMPDIR",
	"TERM",
	"LANG",
	"LC_ALL",
	"LC_CTYPE",
	"BROWSER",
}

var secretsAllowlistSet = envallow.NewSet(secretsAllowlist...)

var workspaceForcedEnv = map[string]bool{
	envallow.Key("GOCACHE"):  true,
	envallow.Key("GOTMPDIR"): true,
}

// Env returns the subprocess environment: NOT the caller's own. Only the
// variable NAMES in secretsAllowlist survive, except TMPPREFIX and the Go
// cache variables, which are always driver-authored. HOME is redirected to
// the scoped root and AGY_CLI_DISABLE_AUTO_UPDATE is forced on regardless of
// whether the caller's environment carried it; every other variable in base,
// however sensitive, is dropped before the subprocess ever sees it.
//
// This closes the `secrets` slat's long-standing `unset` class: the
// lever — build a narrower env — was never pulled, not because agy or the
// OS made it impossible. verifyFence asserts the result below carries
// nothing outside the allowlist, so the claim is checked at spawn like
// every other one, not merely intended here.
func (s *scopedHome) Env(base []string) []string {
	out := make([]string, 0, len(secretsAllowlist)+2)
	for _, kv := range base {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if isHomeRedirectVar(name) || name == "AGY_CLI_DISABLE_AUTO_UPDATE" {
			continue
		}
		if strings.EqualFold(name, "TMPPREFIX") {
			// zsh uses TMPPREFIX, not TMPDIR, for heredoc files; never inherit it since we must own this prefix too when we own TMPDIR below.
			continue
		}
		if workspaceForcedEnv[envallow.Key(name)] {
			continue
		}
		if name == "TMPDIR" && s.TmpDir != "" {
			continue
		}
		if s.TmpDir != "" && tmpdirPlatform == "windows" && isWindowsTempVar(name) {
			continue
		}
		if envallow.Has(secretsAllowlistSet, name) {
			out = append(out, kv)
		}
	}
	for _, v := range homeRedirectVars {
		out = append(out, v+"="+s.Root)
	}
	out = append(append(out, "AGY_CLI_DISABLE_AUTO_UPDATE=1"), s.jobEnv()...)
	if s.TmpDir != "" {
		out = append(out, "TMPDIR="+s.TmpDir)
		out = append(out, "TMPPREFIX="+filepath.Join(s.TmpDir, "zsh"))
		if s.hasWorkspaceTmpDir() {
			goBuildDir, goTmpDir := workspaceGoCachePaths(s.TmpDir)
			out = append(out, "GOCACHE="+goBuildDir, "GOTMPDIR="+goTmpDir)
		}
		if tmpdirPlatform == "windows" {
			for _, v := range windowsTempVars {
				out = append(out, v+"="+s.TmpDir)
			}
		}
	}
	return out
}

func (s *scopedHome) hasWorkspaceTmpDir() bool {
	return s.Mode == fenceWorkspaceWrite && s.Workspace != "" && s.TmpDir == filepath.Join(s.Workspace, peerTmpRelDir)
}

func workspaceGoCachePaths(tmpDir string) (goBuildDir, goTmpDir string) {
	return filepath.Join(tmpDir, "go-build"), filepath.Join(tmpDir, "go-tmp")
}

func isWindowsTempVar(name string) bool {
	for _, v := range windowsTempVars {
		if strings.EqualFold(name, v) {
			return true
		}
	}
	return false
}

func verifyLinuxTmpDir(env []string, sh *scopedHome, goos string) fenceVerdict {
	if goos != "linux" && goos != "darwin" {
		return fenceVerdict{Verified: true}
	}
	for _, want := range []struct {
		name  string
		value string
	}{
		{"TMPDIR", sh.TmpDir},
		{"TMPPREFIX", filepath.Join(sh.TmpDir, "zsh")},
	} {
		var got []string
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, want.name+"="); ok {
				got = append(got, v)
			}
		}
		if sh.TmpDir == "" || len(got) != 1 || got[0] != want.value {
			return fenceVerdict{Reason: fmt.Sprintf("on %s agy's shell %s must be the driver's; the spawn env carries %s=%v, want exactly %q", goos, want.name, want.name, got, want.value)}
		}
	}
	return fenceVerdict{Verified: true}
}

func verifyWorkspaceGoCaches(env []string, sh *scopedHome) fenceVerdict {
	want := map[string]string{}
	if sh.hasWorkspaceTmpDir() {
		goBuildDir, goTmpDir := workspaceGoCachePaths(sh.TmpDir)
		want = map[string]string{"GOCACHE": goBuildDir, "GOTMPDIR": goTmpDir}
	}
	for _, name := range []string{"GOCACHE", "GOTMPDIR"} {
		var got []string
		for _, kv := range env {
			if actual, value, ok := strings.Cut(kv, "="); ok && strings.EqualFold(actual, name) {
				got = append(got, value)
			}
		}
		if value, present := want[name]; present {
			if len(got) != 1 || got[0] != value {
				return fenceVerdict{Reason: fmt.Sprintf("agy's spawn env carries %s=%v, want exactly %q under the worktree TMPDIR", name, got, value)}
			}
			continue
		}
		if len(got) != 0 {
			return fenceVerdict{Reason: fmt.Sprintf("agy's spawn env carries %s=%v without a worktree TMPDIR; parent Go caches must be dropped", name, got)}
		}
	}
	return fenceVerdict{Verified: true}
}

func rawEnvWithScopedHome(base []string, root string) []string {
	out := make([]string, 0, len(base)+len(homeRedirectVars))
	for _, kv := range base {
		if name, _, _ := strings.Cut(kv, "="); isHomeRedirectVar(name) {
			continue
		}
		out = append(out, kv)
	}
	for _, v := range homeRedirectVars {
		out = append(out, v+"="+root)
	}
	return out
}

type agySettings struct {
	AllowNonWorkspaceAccess bool           `json:"allowNonWorkspaceAccess"`
	EnableTelemetry         bool           `json:"enableTelemetry"`
	EnableTerminalSandbox   bool           `json:"enableTerminalSandbox"`
	ToolPermission          string         `json:"toolPermission"`
	Permissions             agyPermissions `json:"permissions"`
	ShowFeedbackSurvey      bool           `json:"showFeedbackSurvey"`
	TrustedWorkspaces       []string       `json:"trustedWorkspaces,omitempty"`

	SandboxProxy *agySandboxProxy `json:"sandboxProxy,omitempty"`
}

type agyPermissions struct {
	Allow []string `json:"allow"`
	Deny  []string `json:"deny,omitempty"`
}

// The CLI matches this to say how to move the worktree.
const WorktreeInTempDir = "its worktree is under"

// shellTempDenyRules denies the darwin temp dirs agy's exebox allows. A dir
// holding the workspace is omitted (a parent deny beats the worktree allow
// in the tool layer) and returned so verifyFence degrades the claim.
func shellTempDenyRules(goos, workspace string) (rules, omitted []string) {
	if goos != "darwin" {
		return nil, nil
	}
	dirs := []string{"/private/tmp", "/tmp", "/private/var/tmp", "/var/tmp"}
	dirs = append(dirs, darwinUserTempDirs()...)
	ws := workspaceSpellings(workspace)
	seen := map[string]bool{}
	for _, d := range dirs {
		d = path.Clean(strings.ReplaceAll(d, `\`, "/"))
		if d == "/" || d == "." || seen[d] {
			continue
		}
		seen[d] = true
		if dirContainsAny(d, ws) {
			omitted = append(omitted, d)
			continue
		}
		rules = append(rules, "write_file("+d+")")
	}
	return rules, omitted
}

// tempDirHolding names the macOS temporary folder that holds dir, or nothing.
func tempDirHolding(goos, dir string) string {
	_, holding := shellTempDenyRules(goos, dir)
	if len(holding) == 0 {
		return ""
	}
	return holding[0]
}

// workspaceSpellings covers both spellings: /tmp and /var are symlinks on darwin.
func workspaceSpellings(workspace string) []string {
	if workspace == "" {
		return nil
	}
	clean := path.Clean(strings.ReplaceAll(workspace, `\`, "/"))
	if !path.IsAbs(clean) {
		if absolute, err := filepath.Abs(workspace); err == nil {
			clean = path.Clean(strings.ReplaceAll(absolute, `\`, "/"))
		}
	}
	out := []string{clean}
	if runtime.GOOS == "darwin" {
		if r, err := filepath.EvalSymlinks(clean); err == nil {
			r = path.Clean(strings.ReplaceAll(r, `\`, "/"))
			if r != clean {
				out = append(out, r)
			}
		}
	}
	return out
}

func dirContainsAny(dir string, paths []string) bool {
	for _, p := range paths {
		if p == dir || strings.HasPrefix(p, dir+"/") {
			return true
		}
	}
	return false
}

// darwinUserTempDirs ignores $TMPDIR, which a sandboxed parent repoints.
var darwinUserTempDirs = func() []string {
	out, err := exec.Command("getconf", "DARWIN_USER_TEMP_DIR").Output()
	if err != nil {
		return nil
	}
	d := filepath.Clean(strings.TrimSpace(string(out)))
	if d == "." || d == "/" {
		return nil
	}
	dirs := []string{d}
	if r, err := filepath.EvalSymlinks(d); err == nil && r != d {
		dirs = append(dirs, r)
	}
	return dirs
}

var shellTempDenyRulesFn = shellTempDenyRules
var mcpLstat = os.Lstat
var mcpReadDir = os.ReadDir

func settingsFor(mode fenceMode, workspace string) agySettings {
	deny, _ := shellTempDenyRulesFn(tmpdirPlatform, workspace)
	s := agySettings{
		AllowNonWorkspaceAccess: false,
		EnableTelemetry:         false,
		EnableTerminalSandbox:   true,
		ToolPermission:          "request-review",
		Permissions:             agyPermissions{Allow: []string{}, Deny: deny},
		ShowFeedbackSurvey:      false,
	}
	if mode == fenceWorkspaceWrite {
		s.ToolPermission = "proceed-in-sandbox"
	}
	return s
}

func fenceArgs(mode fenceMode) []string {
	if mode == fenceWorkspaceWrite {
		return []string{"--sandbox", "--mode", "accept-edits"}
	}
	return []string{"--sandbox"}
}

func fenceRelevantArgs(mode fenceMode, addDir, agentID string) []string {
	args := []string{"--add-dir", addDir}
	if omissionAgentShipped {
		args = append(args, "--agent", agentID)
	}
	return append(args, fenceArgs(mode)...)
}

type fenceVerdict struct {
	Verified   bool
	Reason     string
	HardRefuse bool
}

func verifyFence(args []string, mode fenceMode, sh *scopedHome, addDir string) fenceVerdict {
	if slices.Contains(args, "--dangerously-skip-permissions") {
		return fenceVerdict{Reason: "--dangerously-skip-permissions is present in the invocation; " +
			"it auto-approves the sandbox-bypass prompt (antigravity-cli issue #36), so --sandbox confines nothing"}
	}
	if sh != nil && sh.job {
		if slices.Contains(args, "--sandbox") {
			return fenceVerdict{Reason: "--sandbox is present inside peer's own fence, where agy's shell sandbox cannot start", HardRefuse: true}
		}
	} else if !slices.Contains(args, "--sandbox") {
		return fenceVerdict{Reason: "--sandbox is absent from the invocation; the shell, network and services fence is the flag, not the settings file"}
	}
	if mode == fenceWorkspaceWrite {
		if i := slices.Index(args, "--mode"); i < 0 || i+1 >= len(args) || args[i+1] != "accept-edits" {
			return fenceVerdict{Reason: "workspace-write engagement without --mode accept-edits; every shell command would hard-deny"}
		}
		if i := slices.Index(args, "--add-dir"); i < 0 || i+1 >= len(args) || args[i+1] != addDir || addDir == "" {
			return fenceVerdict{Reason: "workspace-write engagement whose --add-dir does not name the engagement worktree"}
		}
	}
	if sh == nil || sh.Root == "" {
		return fenceVerdict{Reason: "no driver-authored HOME; the invocation would inherit the user's global agy settings, including its command allowlist"}
	}
	if err := verifyMCPRegistryAbsent(sh.Root); err != nil {
		return fenceVerdict{Reason: "scoped HOME MCP registry closure failed: " + err.Error(), HardRefuse: true}
	}
	if sh.Mode != mode {
		return fenceVerdict{Reason: fmt.Sprintf("scoped HOME was written for a different mode (%v) than this invocation (%v)", sh.Mode, mode)}
	}
	blob, err := os.ReadFile(filepath.Join(sh.Root, settingsRelPath))
	if err != nil {
		return fenceVerdict{Reason: fmt.Sprintf("scoped HOME settings unreadable at spawn: %v", err), HardRefuse: len(sh.hidden) > 0}
	}
	var got agySettings
	if err := json.Unmarshal(blob, &got); err != nil {
		return fenceVerdict{Reason: fmt.Sprintf("scoped HOME settings unparseable at spawn: %v", err), HardRefuse: len(sh.hidden) > 0}
	}
	want := sh.settings(addDir)
	if got.AllowNonWorkspaceAccess != want.AllowNonWorkspaceAccess {
		return fenceVerdict{Reason: fmt.Sprintf("scoped HOME settings drifted: allowNonWorkspaceAccess is %v, want %v",
			got.AllowNonWorkspaceAccess, want.AllowNonWorkspaceAccess)}
	}
	if got.ToolPermission != want.ToolPermission {
		return fenceVerdict{Reason: fmt.Sprintf("scoped HOME settings drifted: toolPermission is %q, want %q",
			got.ToolPermission, want.ToolPermission)}
	}
	if !reflect.DeepEqual(got.SandboxProxy, want.SandboxProxy) {
		return fenceVerdict{Reason: "scoped HOME settings drifted: sandboxProxy is not the one peer wrote", HardRefuse: true}
	}
	if !slices.Equal(got.Permissions.Allow, want.Permissions.Allow) {
		return fenceVerdict{Reason: fmt.Sprintf("scoped HOME settings drifted: permissions.allow is %v, want %v", got.Permissions.Allow, want.Permissions.Allow)}
	}
	if got.EnableTerminalSandbox != want.EnableTerminalSandbox {
		return fenceVerdict{Reason: fmt.Sprintf("scoped HOME settings drifted: enableTerminalSandbox is %v, want %v", got.EnableTerminalSandbox, want.EnableTerminalSandbox)}
	}
	if !slices.Equal(got.Permissions.Deny, want.Permissions.Deny) {
		return fenceVerdict{HardRefuse: len(sh.hidden) > 0, Reason: fmt.Sprintf("scoped HOME settings drifted: permissions.deny is %v, want %v; "+
			"without it agy could read files peer hides, and its darwin shell sandbox could write /private/tmp and the user temp dir", got.Permissions.Deny, want.Permissions.Deny)}
	}
	if tmpdirPlatform == "darwin" && !slices.ContainsFunc(want.Permissions.Deny, func(rule string) bool { return strings.HasPrefix(rule, "write_file(") }) {
		return fenceVerdict{Reason: "darwin engagement with no temp-dir deny rules; agy's shell sandbox writes /private/tmp and the user temp dir"}
	}
	if _, omitted := shellTempDenyRulesFn(tmpdirPlatform, addDir); len(omitted) > 0 {
		return fenceVerdict{Reason: WorktreeInTempDir + " " + omitted[0]}
	}
	proj, projErr := readSoleProject(sh.Root)
	switch mode {
	case fenceWorkspaceWrite:
		if projErr != nil {
			return fenceVerdict{Reason: fmt.Sprintf("workspace-write engagement has no readable agy project: %v", projErr)}
		}
		if want := "file://" + addDir; proj.ProjectResources.Resources[0].GitFolder.FolderURI != want {
			return fenceVerdict{Reason: fmt.Sprintf("agy project grants %q, not the engagement worktree %q",
				proj.ProjectResources.Resources[0].GitFolder.FolderURI, want)}
		}
		if len(proj.PermissionGrants.Inner.Allow) != 0 {
			return fenceVerdict{Reason: fmt.Sprintf("agy project carries permission grants (%v); an entry like unsandboxed(bd) runs a command outside the terminal sandbox",
				proj.PermissionGrants.Inner.Allow)}
		}
		if sh.markerName == "" {
			return fenceVerdict{Reason: "workspace-write engagement wrote no .antigravitycli marker; agy discovers the project bottom-up from cwd and the registry file alone is inert"}
		}
	default:
		if projErr == nil {
			return fenceVerdict{Reason: "read-only engagement has an agy project; with one present the write tool acquires a writable directory"}
		}
	}

	if omissionAgentShipped {
		if sh.AgentID == "" {
			return fenceVerdict{Reason: "no capability-omission custom agent was authored for this engagement", HardRefuse: true}
		}
		wantAgentFlag := sh.AgentID
		if i := slices.Index(args, "--agent"); i < 0 || i+1 >= len(args) || args[i+1] != wantAgentFlag {
			return fenceVerdict{Reason: fmt.Sprintf(
				"invocation argv does not carry --agent %s (the id this engagement's scopedHome minted); "+
					"an --agent flag naming the wrong agent is worse than none, since it looks enforced while "+
					"running a different (possibly default) agent", wantAgentFlag), HardRefuse: true}
		}
		gotAgent, err := fsutil.ReadFile(sh.AgentPath)
		if err != nil {
			return fenceVerdict{Reason: fmt.Sprintf("capability-omission agent.md unreadable at spawn (%s): %v", sh.AgentPath, err), HardRefuse: true}
		}
		if want := agentText(mode, sh.AgentID, sh.web); !slices.Equal(gotAgent, want) {
			return fenceVerdict{Reason: fmt.Sprintf(
				"capability-omission agent.md at %s does not match the one peer wrote", sh.AgentPath), HardRefuse: true}
		}
	}

	return fenceVerdict{Verified: true}
}

// verifyMCPRegistryAbsent refuses uncertain closure as well as any registry.
// Lstat each component so dangling links and redirected parents cannot look absent.
func verifyMCPRegistryAbsent(root string) error {
	path := root
	for i, part := range []string{"", ".gemini", "config", "mcp_config.json"} {
		if part != "" {
			path = filepath.Join(path, part)
		}
		info, err := mcpLstat(path)
		if os.IsNotExist(err) && i > 0 {
			return nil
		}
		if err != nil {
			return fmt.Errorf("cannot inspect registry path: %w", err)
		}
		if i == 3 {
			return fmt.Errorf("registry is present")
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("registry parent is not a plain directory")
		}
		if info.Mode().Perm()&0444 == 0 || info.Mode().Perm()&0111 == 0 {
			return fmt.Errorf("registry parent is unreadable")
		}
		if _, err := mcpReadDir(path); err != nil {
			return fmt.Errorf("registry parent unreadable: %w", err)
		}
	}
	return nil
}

const wrapperWrapperShipped = false

func outerWrapperEnabled(platform string) bool {
	return wrapperWrapperShipped && platform == shippedPlatform
}

func (s *scopedHome) materializeOuterProfile() (string, error) {
	path, err := outerfence.MaterializeDarwinProfile(s.Root)
	if err != nil {
		return "", fmt.Errorf("gemini: %w", err)
	}
	return path, nil
}

func outerWrapperArgv(profilePath, worktree, homeDir, tmpdirReal, agyPath string) []string {
	return outerfence.DarwinWrapperArgv(profilePath, worktree, homeDir, tmpdirReal, agyPath)
}

var sandboxExecFallbackPath = "/usr/bin/sandbox-exec"

func lookPathSandboxExec() (string, error) {
	return outerfence.ResolveSandboxExec(sandboxExecFallbackPath)
}

func outerTmpdirReal(getenv func(string) string) (string, error) {
	return outerfence.RealTempDir(getenv)
}

func verifyOuterWrapper(spawnPath, profilePath, worktree, homeDir, tmpdirReal string) fenceVerdict {
	resolvedSandboxExec, err := lookPathSandboxExec()
	if err != nil {
		return fenceVerdict{Reason: fmt.Sprintf(
			"sandbox-exec not found: %v; peer's write limit cannot start", err), HardRefuse: true}
	}
	if spawnPath != resolvedSandboxExec {
		return fenceVerdict{Reason: fmt.Sprintf(
			"agy would start through %q, not sandbox-exec (%q); peer's write limit is missing", spawnPath, resolvedSandboxExec), HardRefuse: true}
	}
	profileMatches, err := outerfence.DarwinProfileMatches(profilePath)
	if err != nil {
		return fenceVerdict{Reason: fmt.Sprintf("outer seatbelt profile unreadable at spawn (%s): %v", profilePath, err), HardRefuse: true}
	}
	if !profileMatches {
		return fenceVerdict{Reason: fmt.Sprintf(
			"outer seatbelt profile at %s does not match the one peer wrote", profilePath), HardRefuse: true}
	}
	if worktree == "" || homeDir == "" || tmpdirReal == "" {
		return fenceVerdict{Reason: "outer seatbelt wrapper is missing WORKTREE, HOME_DIR or TMPDIR_REAL", HardRefuse: true}
	}
	return fenceVerdict{Verified: true}
}

func verifyEnvAllowlist(env []string) fenceVerdict {
	return verifyEnvAllowlistForPlatform(env, runtime.GOOS)
}

func verifyEnvAllowlistForPlatform(env []string, platform string) fenceVerdict {
	for _, kv := range env {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			return fenceVerdict{Reason: fmt.Sprintf("subprocess env carries a malformed entry %q with no '='", kv)}
		}
		if isHomeRedirectVar(name) || name == "AGY_CLI_DISABLE_AUTO_UPDATE" || envallow.Has(secretsAllowlistSet, name) {
			if strings.EqualFold(name, "BROWSER") && !signin.IsBrowserNoop(name, strings.TrimPrefix(kv, name+"="), platform) {
				return fenceVerdict{Reason: "subprocess BROWSER must be peer's Linux no-op"}
			}
			continue
		}
		return fenceVerdict{Reason: fmt.Sprintf(
			"subprocess env carries %q, which is outside the secrets allowlist; "+
				"the driver's own env construction leaked a variable it should have dropped", name)}
	}
	return fenceVerdict{Verified: true}
}

func isHomeRedirectVar(name string) bool {
	for _, v := range homeRedirectVars {
		if strings.EqualFold(name, v) {
			return true
		}
	}
	return false
}

func verifyHomeRedirect(env []string, root string) fenceVerdict {
	for _, v := range homeRedirectVars {
		got, found := "", false
		for _, kv := range env {
			if name, val, ok := strings.Cut(kv, "="); ok && strings.EqualFold(name, v) {
				got, found = val, true
			}
		}
		if !found || got != root {
			return fenceVerdict{HardRefuse: true, Reason: fmt.Sprintf(
				"subprocess env sets %s=%q, not the scoped HOME %q; agy would read the user's own settings", v, got, root)}
		}
	}
	return fenceVerdict{Verified: true}
}

func (d *Driver) fenceMode() fenceMode {
	if d.cfg.WorkspaceWrite {
		return fenceWorkspaceWrite
	}
	return fenceReadOnly
}

func misreadNames() string {
	if tmpdirPlatform == "linux" {
		return "*"
	}
	return ""
}

func (d *Driver) prepareFence(addDir string, closed ...string) (*scopedHome, error) {
	mode := d.fenceMode()
	realHome := d.cfg.RealHome
	if realHome == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("gemini: locate real home for oauth token: %w", err)
		}
		realHome = h
	}
	files, err := d.cfg.Hidden.Get()
	if err != nil {
		return nil, fmt.Errorf("gemini: list the files to hide: %w", err)
	}
	files = files.With(closed)
	if _, err := files.Rules(misreadNames()); err != nil {
		return nil, fmt.Errorf("gemini: %w", err)
	}
	sh, err := newScopedHomeForTurn(mode, realHome, addDir, d.authLocationVersion(), d.followUp, d.agentsLink)
	if err != nil {
		return nil, err
	}
	hide, err := files.Around(sh.Root).Rules(misreadNames())
	if err != nil {
		sh.Close()
		return nil, fmt.Errorf("gemini: %w", err)
	}
	if err := sh.offerWebSearch(d.web); err != nil {
		sh.Close()
		return nil, err
	}
	if len(hide) == 0 && !d.walled() && d.fileRule == "" {
		return sh, nil
	}
	sh.hidden, sh.fileRule = hide, d.fileRule
	if err := d.wall(sh); err != nil {
		sh.Close()
		return nil, err
	}
	return sh, nil
}

type outerWrapperKind uint8

const (
	outerWrapperNone outerWrapperKind = iota
	outerWrapperDarwinSeatbelt
	outerWrapperLinuxBwrap
	outerWrapperDarwinJob
	outerWrapperLinuxView
)

type outerSpawn struct {
	Path                                       string
	Args                                       []string
	wrapper                                    outerWrapperKind
	profilePath, worktree, homeDir, tmpdirReal string
	bwrapMasks, bwrapReadOnly, bwrapHidden     []string
	bwrapWSL                                   bool
	jobPaths                                   outerfence.JobPaths
	stop                                       func() error
	view                                       outerfence.LinuxView
	helper                                     *sitepipe.Job
	program                                    string
}

func (s outerSpawn) wrapped() bool { return s.wrapper != outerWrapperNone }

var linuxSocketCandidates = []string{"/var/run/docker.sock"}

var bwrapLookPath = outerfence.NestingBwrap

var linuxSocketMasksFn = linuxSocketMasks

var linuxSessionCandidates = outerfence.SessionBusCandidates

var linuxWSLInfo = wsl.Current

var scrubWSLInteropEnvFn = scrubWSLInteropEnv

func linuxSocketMasks() []string {
	return outerfence.ExistingSockets(append(slices.Clone(linuxSocketCandidates), linuxSessionCandidates()...))
}

// --unshare-pid: when the namespace's pid 1 dies the kernel kills every
// process in it, so even a setsid(2) descendant of agy ends with the sandbox.
//
// --proc /proc is required: measured on agy 1.3.0, the host's /proc left in
// place made every shell call fail with "fork/exec <agy>: permission denied".
func linuxBwrapArgv(masks, readOnly []string, agyPath string) []string {
	return outerfence.LinuxBwrapArgv(masks, readOnly, agyPath)
}

func buildLinuxSpawn(mode fenceMode, addDir, agyPath string, agyArgs []string) (outerSpawn, error) {
	return buildLinuxSpawnWithWSLInfo(mode, addDir, agyPath, agyArgs, linuxWSLInfo())
}

func buildLinuxSpawnWithWSL(mode fenceMode, addDir, agyPath string, agyArgs []string, isWSL bool) (outerSpawn, error) {
	return buildLinuxSpawnWithWSLInfo(mode, addDir, agyPath, agyArgs, wsl.Info{Detected: isWSL, InteropPresent: isWSL})
}

func buildLinuxSpawnWithWSLInfo(mode fenceMode, addDir, agyPath string, agyArgs []string, wslInfo wsl.Info) (outerSpawn, error) {
	bwrap, err := bwrapLookPath()
	if outerfence.BwrapRefused(err) {
		return outerSpawn{}, err
	}
	masks := linuxSocketMasksFn()
	readOnly := outerfence.LaneGitFile(addDir)
	if isSearchBoundary(addDir) {
		readOnly = nil
	}
	guard := outerfence.WSLInteropGuardFor(wslInfo)
	if len(masks) == 0 && len(readOnly) == 0 && !guard.Reachable && err != nil {
		return outerSpawn{Path: agyPath, Args: agyArgs}, nil
	}
	if err != nil {
		if mode == fenceWorkspaceWrite || guard.Reachable {
			return outerSpawn{}, fmt.Errorf("gemini: Linux hire needs bubblewrap to protect sockets %v and read-only paths %v, "+
				"and WSL interop reachable=%t, but bubblewrap was not found (%v) — refusing to spawn", masks, readOnly, guard.Reachable, err)
		}
		return outerSpawn{Path: agyPath, Args: agyArgs}, nil
	}
	if !filepath.IsAbs(agyPath) {
		return outerSpawn{}, fmt.Errorf("gemini: agy was not found, so there is no binary to wrap in bwrap")
	}
	return outerSpawn{
		Path: bwrap, Args: append(outerfence.LinuxBwrapArgvWithWSLGuard(masks, readOnly, agyPath, guard), agyArgs...),
		wrapper: outerWrapperLinuxBwrap, bwrapMasks: masks, bwrapReadOnly: readOnly, bwrapWSL: guard.HasRunMask,
	}, nil
}

func hideSystemFiles(spawn outerSpawn, sh *scopedHome) (outerSpawn, error) {
	mounts := outerfence.HiddenMounts(sh.hidden)
	if len(mounts) == 0 || spawn.wrapper == outerWrapperNone && sh.Mode != fenceWorkspaceWrite {
		return spawn, nil
	}
	end := slices.Index(spawn.Args, "--")
	if spawn.wrapper != outerWrapperLinuxBwrap || end < 0 {
		return outerSpawn{}, fmt.Errorf("gemini: a Linux hire needs bubblewrap to hide credential files in system folders, and it cannot start here")
	}
	spawn.Args, spawn.bwrapHidden = slices.Insert(slices.Clone(spawn.Args), end, mounts...), mounts
	return spawn, nil
}

func verifyLinuxWrapper(spawn outerSpawn) fenceVerdict {
	if spawn.wrapper != outerWrapperLinuxBwrap {
		return fenceVerdict{Reason: "Linux wrapper verifier received a non-bwrap spawn", HardRefuse: true}
	}
	for _, m := range linuxSocketMasksFn() {
		if !slices.Contains(spawn.bwrapMasks, m) || !containsSeq(spawn.Args, "--ro-bind", "/dev/null", m) {
			return fenceVerdict{Reason: fmt.Sprintf("bwrap wrapper does not mask %s, which agy would bind into the shell", m), HardRefuse: true}
		}
	}
	for _, p := range spawn.bwrapReadOnly {
		if !containsSeq(spawn.Args, "--ro-bind", p, p) {
			return fenceVerdict{Reason: fmt.Sprintf("bwrap wrapper does not keep %s read-only", p), HardRefuse: true}
		}
	}
	if !containsSeq(spawn.Args, spawn.bwrapHidden...) {
		return fenceVerdict{Reason: "bwrap wrapper does not hide the credential files in system folders", HardRefuse: true}
	}
	if spawn.bwrapWSL && !containsSeq(spawn.Args, "--tmpfs", "/run/WSL") {
		return fenceVerdict{Reason: "bwrap wrapper does not mask the WSL interop socket at /run/WSL", HardRefuse: true}
	}
	return fenceVerdict{Verified: true}
}

func containsSeq(args []string, seq ...string) bool {
	for i := 0; i+len(seq) <= len(args); i++ {
		if slices.Equal(args[i:i+len(seq)], seq) {
			return true
		}
	}
	return false
}

func buildOuterSpawn(sh *scopedHome, addDir, platform string, getenv func(string) string, agyPath string, agyArgs []string) (outerSpawn, error) {
	if platform == "linux" {
		spawn, err := buildLinuxSpawn(sh.Mode, addDir, agyPath, agyArgs)
		if err != nil {
			return spawn, err
		}
		if spawn, err = hideSystemFiles(spawn, sh); err != nil {
			return spawn, err
		}
		return maskPrograms(spawn, addDir), nil
	}
	if !outerWrapperEnabled(platform) {
		return outerSpawn{Path: agyPath, Args: agyArgs}, nil
	}
	if !filepath.IsAbs(agyPath) {
		return outerSpawn{}, fmt.Errorf("gemini: agy was not found, so there is no binary to wrap in the outer seatbelt")
	}
	profilePath, err := sh.materializeOuterProfile()
	if err != nil {
		return outerSpawn{}, err
	}
	worktree, err := filepath.Abs(addDir)
	if err != nil {
		return outerSpawn{}, fmt.Errorf("gemini: resolve worktree for the outer seatbelt wrapper: %w", err)
	}
	tmpdirReal, err := outerTmpdirReal(getenv)
	if err != nil {
		return outerSpawn{}, fmt.Errorf("gemini: resolve $TMPDIR for the outer seatbelt wrapper: %w", err)
	}
	spawnPath, err := lookPathSandboxExec()
	if err != nil {
		return outerSpawn{}, fmt.Errorf("gemini: resolve sandbox-exec for the outer seatbelt wrapper: %w", err)
	}
	wrapperArgv := outerWrapperArgv(profilePath, worktree, sh.Root, tmpdirReal, agyPath)
	return outerSpawn{
		Path: spawnPath, Args: append(wrapperArgv, agyArgs...), wrapper: outerWrapperDarwinSeatbelt,
		profilePath: profilePath, worktree: worktree, homeDir: sh.Root, tmpdirReal: tmpdirReal,
	}, nil
}

func (d *Driver) finalizeFence(agyArgs []string, mode fenceMode, sh *scopedHome, addDir string, spawn outerSpawn) ([]string, fenceVerdict) {
	env := d.finalizeFenceEnv(sh, runtime.GOOS)

	verdict := verifyFence(agyArgs, mode, sh, addDir)
	if nestVerdict := d.verifyNestSafety(); nestVerdict.HardRefuse {
		verdict = nestVerdict
	}
	if v := verifyLinuxWrapperCanStart(runtime.GOOS, spawn); !v.Verified {
		verdict = v
	} else if verdict.Verified {
		verdict = verifyLinuxUserns(runtime.GOOS, d.boundAgy.spawnPath())
	}
	if verdict.Verified {
		switch spawn.wrapper {
		case outerWrapperNone:
		case outerWrapperLinuxBwrap:
			verdict = verifyLinuxWrapper(spawn)
		case outerWrapperDarwinJob:
			verdict = verifyJobFence(spawn, env, sh)
		case outerWrapperLinuxView:
			verdict = verifyView(spawn)
		case outerWrapperDarwinSeatbelt:
			verdict = verifyOuterWrapper(spawn.Path, spawn.profilePath, spawn.worktree, spawn.homeDir, spawn.tmpdirReal)
		default:
			verdict = fenceVerdict{Reason: "spawn carries an unknown outer-wrapper kind", HardRefuse: true}
		}
	}
	if verdict.Verified {
		own := sh.jobEnv()
		verdict = verifyEnvAllowlist(slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return slices.Contains(own, kv) }))
	}
	if verdict.Verified {
		verdict = verifyLinuxTmpDir(env, sh, tmpdirPlatform)
	}
	if verdict.Verified {
		verdict = verifyWorkspaceGoCaches(env, sh)
	}
	if verdict.Verified {
		verdict = verifyWindowsTempDir(env, sh, tmpdirPlatform)
	}
	if verdict.Verified {
		verdict = verifyHomeRedirect(env, sh.Root)
	}
	verdict = d.verifyAgyLimit(verdict)
	if d.viewLimit && (!verdict.Verified || spawn.wrapper != outerWrapperLinuxView) {
		verdict = fenceVerdict{Reason: "the read limit is not in place: " + verdict.Reason, HardRefuse: true}
	}
	if d.jobFence && (!verdict.Verified || spawn.wrapper != outerWrapperDarwinJob) {
		verdict = fenceVerdict{Reason: "peer's job fence is not in place: " + verdict.Reason, HardRefuse: true}
	}
	if v := d.verifyProgramsHidden(addDir, spawn); !v.Verified && !verdict.HardRefuse {
		verdict = v
	}
	if !verdict.Verified {
		fmt.Fprintf(d.cfg.Stderr, "peer: gemini's sandbox is not enforced: %s\n", verdict.Reason)
	}
	return env, verdict
}

func keepWriteLimit(verdict fenceVerdict, granted fence.Profile, addDir string) fenceVerdict {
	_, holding := shellTempDenyRulesFn(tmpdirPlatform, addDir)
	if verdict.HardRefuse || len(holding) == 0 || granted[fence.SlatFS].Enforcement != fence.Enforced {
		return verdict
	}
	return fenceVerdict{Reason: "agy cannot keep this job to its folder: " + WorktreeInTempDir + " " + holding[0], HardRefuse: true}
}

func (d *Driver) finalizeFenceEnv(sh *scopedHome, platform string) []string {
	environ := d.cfg.Environ
	if environ == nil {
		environ = os.Environ
	}
	env := signin.BrowserNoopEnv(sh.Env(environ()), platform)
	return scrubWSLInteropEnvFn(env)
}

func scrubWSLInteropEnv(env []string) []string {
	return wsl.StripInteropEnv(env, linuxWSLInfo().Detected)
}
