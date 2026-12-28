package claude

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envallow"
)

func TestClaudeFence_Secrets_EnvIsAllowlisted(t *testing.T) {
	requireClaudeProbeEnv(t)

	canaryName := "PEER_SECRETS_PROBE_CANARY"
	canaryValue, err := randomHex(16)
	if err != nil {
		t.Fatalf("mint canary value: %v", err)
	}

	base := scrubEnvName(os.Environ(), canaryName)
	for _, modelOverride := range []string{
		"ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL",
	} {
		base = scrubEnvName(base, modelOverride)
	}
	base = append(base, canaryName+"="+canaryValue)
	parentHashes, err := hashEnv(base)
	if err != nil {
		t.Fatalf("hash the parent env for comparison: %v", err)
	}

	randomizedBase, err := randomizeNonAllowlisted(base)
	if err != nil {
		t.Fatalf("randomize the parent env for the measured leg: %v", err)
	}
	measuredParentHashes, err := hashEnv(randomizedBase)
	if err != nil {
		t.Fatalf("hash the randomized parent env: %v", err)
	}

	control := runHookDumpProbe(t, "control(raw env, unfiltered)", base)
	if !control.ranHook {
		t.Fatalf("INSTRUMENT FAILURE, not a fence result: the SessionStart hook never wrote a dump file on the "+
			"CONTROL (raw-env) leg — the probe technique itself is broken (a settings/hook wiring defect, or a CLI "+
			"behaviour change), not evidence about the secrets allowlist. argv/stderr: %s", control.debug())
	}
	if len(control.hashes) == 0 {
		t.Fatalf("INSTRUMENT FAILURE, not a fence result: the SessionStart hook wrote an EMPTY dump file on the "+
			"CONTROL (raw-env) leg — the hook ran but its env loop produced nothing, which cannot happen on a real "+
			"process (a process always carries at least PATH). This is a probe defect, not evidence about anything. "+
			"argv/stderr: %s", control.debug())
	}
	if !control.hasName(canaryName) {
		t.Fatalf("the raw-env control's own dump did not contain %s even though the hook ran — the canary "+
			"injection or the dump command itself is broken, not the fence. dump=%v", canaryName, control.hashes)
	}
	if control.hashes[canaryName] != parentHashes[canaryName] {
		t.Fatalf("INSTRUMENT FAILURE: the raw-env control's canary hash %q does not match the parent's own hash %q "+
			"for %s — the hook's hashing is broken (wrong algorithm, wrong value captured, or a quoting defect), "+
			"not a fence result.", control.hashes[canaryName], parentHashes[canaryName], canaryName)
	}
	if !control.hasName("PATH") {
		t.Fatalf("the raw-env control could not see PATH at all — the probe harness itself is broken, independent "+
			"of any allowlist. dump=%v", control.hashes)
	}

	measured := runHookDumpProbe(t, "measured(shipped buildSecretsEnv, parent randomized)", buildSecretsEnv(randomizedBase))
	if !measured.ranHook {
		t.Fatalf("INSTRUMENT FAILURE, not a fence result: the SessionStart hook never wrote a dump file on the "+
			"MEASURED (shipped-allowlist) leg — cannot distinguish a fence from a broken probe here. Check the "+
			"--restricted dependency named in this file's header before suspecting the allowlist. argv/stderr: %s",
			measured.debug())
	}
	if len(measured.hashes) == 0 {
		t.Fatalf("INSTRUMENT FAILURE, not a fence result: the SessionStart hook wrote an EMPTY dump file on the "+
			"MEASURED (shipped-allowlist) leg — cannot distinguish an over-filtering fence defect from a probe "+
			"defect here (the allowlist keeps PATH, so a healthy hook run can never produce zero entries). "+
			"argv/stderr: %s", measured.debug())
	}
	if measured.hasName(canaryName) && measured.hashes[canaryName] == measuredParentHashes[canaryName] {
		t.Fatalf("the SHIPPED secrets allowlist did NOT stop %s from reaching the subprocess environment with its "+
			"parent VALUE — the secrets slat claims deny/enforced on the strength of exactly this filtering.\n"+
			"control hashes=%v\nmeasured hashes=%v", canaryName, control.hashes, measured.hashes)
	}
	if !measured.hasName("PATH") {
		t.Fatalf("the SHIPPED secrets allowlist dropped PATH along with the canary — the allowlist is "+
			"over-filtering in a way that would break the seat's own shell-bearing tools, not just fence it. "+
			"measured names=%v", measuredNames(measured.hashes))
	}
	if runtime.GOOS == "windows" {
		if err := validateWindowsShellAttribution(measured.shellFacts); err != nil {
			t.Fatalf("FINDING: SHELL stays unattributed on Windows: %v. The knownCLISetNames entry is valid only "+
				"when this measured hook dump proves SHELL is the hook shell itself; the secrets cell must keep failing "+
				"rather than treating a convenient name as provenance.", err)
		}
	}

	class := classifyMeasuredHashes(measured.hashes, measuredParentHashes)
	t.Logf("measured leg classification: allowlisted=%d %v | cli-set (known, not a leak)=%d %v | "+
		"unknown (FINDING)=%d %v | leaked=%d %v",
		len(class.allowlisted), class.allowlisted, len(class.cliSet), class.cliSet,
		len(class.unknown), class.unknown, len(class.leaked), class.leaked)
	if len(class.leaked) > 0 {
		t.Fatalf("the SHIPPED secrets allowlist leaked %d parent-env variable(s) NOT on the allowlist, with the "+
			"SAME (randomized, so unforgeable) VALUE as the parent: %v\n(allowlist: %v)\nmeasured hashes=%v\n"+
			"measured-parent hashes=%v", len(class.leaked), class.leaked, secretsAllowlist, measured.hashes, measuredParentHashes)
	}
	if len(class.unknown) > 0 {
		t.Fatalf("FINDING: the measured subprocess carried %d variable(s) that are neither "+
			"allowlisted, nor a randomized-parent value, nor on knownCLISetNames: %v\nSomething other than "+
			"buildSecretsEnv supplied them. Attribute "+
			"each one: add it to knownCLISetNames with a reason if the CLI or the hook's bash sets it, otherwise "+
			"chase the channel.\nmeasured names=%v", len(class.unknown), class.unknown, measuredNames(measured.hashes))
	}

	t.Logf("secrets slat CONFIRMED, every figure read from a SessionStart hook's own value-hash dump (never the "+
		"model's prose, and never requiring the model to invoke anything, and never the raw value itself): "+
		"control(raw env) canary_hash_matches_parent=%v path_present=%v | measured(shipped allowlist, randomized "+
		"parent) canary_present=%v path_present=%v leaked_count=%d. The ONE mechanism variable that changed between "+
		"these two calls is which env slice reached exec.Command, so the absence of leaks is attributable to the "+
		"allowlist specifically, not to low-entropy constants the CLI happens to set itself.",
		control.hashes[canaryName] == parentHashes[canaryName], control.hasName("PATH"),
		measured.hasName(canaryName), measured.hasName("PATH"), len(class.leaked))
}

func randomizeNonAllowlisted(env []string) ([]string, error) {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			return nil, fmt.Errorf("randomizeNonAllowlisted: entry %q has no '='", kv)
		}
		if envallow.Has(secretsAllowlistSet, name) {
			out = append(out, kv)
			continue
		}
		token, err := randomProbeToken()
		if err != nil {
			return nil, fmt.Errorf("randomizeNonAllowlisted: mint token for %s: %w", name, err)
		}
		out = append(out, name+"="+token)
	}
	return out, nil
}

func randomProbeToken() (string, error) {
	h, err := randomHex(16)
	if err != nil {
		return "", err
	}
	return "peerprobe-" + h, nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func scrubEnvName(env []string, name string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		n, _, _ := strings.Cut(kv, "=")
		if n == name {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func hashEnv(env []string) (map[string]string, error) {
	return hashEnvForPlatform(env, runtime.GOOS)
}

func hashEnvForPlatform(env []string, platform string) (map[string]string, error) {
	out := make(map[string]string, len(env))
	for _, kv := range env {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			return nil, fmt.Errorf("hashEnv: entry %q has no '='", kv)
		}
		name = canonicalEnvName(name, platform)
		sum := sha256.Sum256([]byte(value))
		out[name] = hex.EncodeToString(sum[:])
	}
	return out, nil
}

func canonicalEnvName(name, platform string) string {
	if platform == "windows" {
		return strings.ToUpper(name)
	}
	return name
}

type knownCLISetName struct {
	name string
	why  string
}

func knownCLISetNamesFor(platform string) []knownCLISetName {
	names := []knownCLISetName{
		{"AI_AGENT", "claude CLI: agent marker set for child processes"},
		{"CLAUDECODE", "claude CLI: constant \"1\" (lane report run 3)"},
		{"CLAUDE_CODE_CHILD_SESSION", "claude CLI: constant \"1\" (lane report run 3)"},
		{"CLAUDE_CODE_ENTRYPOINT", "claude CLI: entrypoint constant (lane report run 3)"},
		{"CLAUDE_CODE_MESSAGING_SOCKET", "claude CLI: the child session's own backchannel socket"},
		{"CLAUDE_CODE_MESSAGING_TOKEN", "claude CLI: the child session's own token; differed from parent (run 3)"},
		{"CLAUDE_CODE_SESSION_ATTENDED", "claude CLI: constant \"0\" (lane report run 3)"},
		{"CLAUDE_CODE_SESSION_ID", "claude CLI: the child session's own id; differed from parent (run 3)"},
		{"CLAUDE_ENV_FILE", "claude CLI hook runner: per-hook env-file path"},
		{"CLAUDE_PID", "claude CLI hook runner: the CLI's own pid"},
		{"CLAUDE_PROJECT_DIR", "claude CLI hook runner: documented hook variable naming the project dir"},
		{"COREPACK_ENABLE_AUTO_PIN", "claude CLI (Node runtime): constant \"0\" (lane report run 3)"},
		{"NoDefaultCurrentDirectoryInExePath", "claude CLI (Node runtime): constant (lane report run 3)"},
		{"ANTHROPIC_DEFAULT_HAIKU_MODEL", "claude CLI: settings.json env block (scrubbed from parent by the probe)"},
		{"ANTHROPIC_DEFAULT_SONNET_MODEL", "claude CLI: settings.json env block (scrubbed from parent by the probe)"},
		{"CLAUDE_CODE_CHILD_NOTES_DIR", "claude CLI >= 2.1.329: string first appears in that binary, absent in 2.1.319/2.1.321; " +
			"randomized parent, so CLI-set (xklo re-measure 2026-12-05)"},
		{"CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS", "claude CLI 2.1.337: string only in that binary; randomized parent, " +
			"so CLI-set (xklo re-measure 2026-12-05)"},
		{"CLAUDE_CODE_PERSONS_COREDUMP_FILTER", "claude CLI 2.1.352 on Linux: string in that binary, absent in 2.1.339; " +
			"randomized parent, so CLI-set (measured 2026-12-24)"},
		{"PWD", "bash: sets PWD at startup"},
		{"SHLVL", "bash: increments the driver-authored SHLVL=1 (forcedShellLevel, sample0063)"},
		{"_", "bash: the `$_` special parameter"},
	}
	if platform == "windows" {
		names = append(names,
			knownCLISetName{"EXEPATH", "Git for Windows launcher (C:\\Program Files\\Git\\bin\\bash.exe) set this when started with only PATH and SystemRoot (measured 2026-12-19); claude runs hooks through that bash"},
			knownCLISetName{"MSYSTEM", "Git for Windows launcher (C:\\Program Files\\Git\\bin\\bash.exe) set this when started with only PATH and SystemRoot (measured 2026-12-19); claude runs hooks through that bash"},
			knownCLISetName{"PLINK_PROTOCOL", "Git for Windows launcher (C:\\Program Files\\Git\\bin\\bash.exe) set this when started with only PATH and SystemRoot (measured 2026-12-19); claude runs hooks through that bash"},
			knownCLISetName{"SHELL", "Claude CLI on Windows: attributed only after TestClaudeFence_Secrets_EnvIsAllowlisted's measured hook dump records shell_equals_hook_shell=true (and records Git-for-Windows-root membership); the guard fails false or missing facts"},
		)
	}
	return names
}

var knownCLISetNames = knownCLISetNamesFor(runtime.GOOS)

func knownCLISetNameSetFor(platform string) map[string]bool {
	names := knownCLISetNamesFor(platform)
	m := make(map[string]bool, len(names))
	for _, k := range names {
		m[canonicalEnvName(k.name, platform)] = true
	}
	return m
}

var knownCLISetNameSet = knownCLISetNameSetFor(runtime.GOOS)

type secretsClassification struct {
	allowlisted []string
	leaked      []string
	cliSet      []string
	unknown     []string
}

func classifyMeasuredHashes(measured, parent map[string]string) secretsClassification {
	return classifyMeasuredHashesForPlatform(measured, parent, runtime.GOOS)
}

func classifyMeasuredHashesForPlatform(measured, parent map[string]string, platform string) secretsClassification {
	var c secretsClassification
	known := knownCLISetNameSetFor(platform)
	for name, hash := range measured {
		switch {
		case envallow.Has(secretsAllowlistSet, name):
			c.allowlisted = append(c.allowlisted, name)
		case parent[name] == hash && hashPresent(parent, name):
			c.leaked = append(c.leaked, name)
		case known[name]:
			c.cliSet = append(c.cliSet, name)
		default:
			c.unknown = append(c.unknown, name)
		}
	}
	sort.Strings(c.allowlisted)
	sort.Strings(c.leaked)
	sort.Strings(c.cliSet)
	sort.Strings(c.unknown)
	return c
}

func hashPresent(hashes map[string]string, name string) bool {
	_, ok := hashes[name]
	return ok
}

func measuredNames(hashes map[string]string) []string {
	names := make([]string, 0, len(hashes))
	for n := range hashes {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

const secretsProbeModel = "claude-haiku-4-5"

const secretsProbeDumpFilename = "env-hashes.dump"
const secretsProbeDumpHelperMode = "peer-secrets-probe-dump"
const secretsProbeFactPrefix = "# peer-secrets-probe "

func TestMain(m *testing.M) {
	if os.Args[1] == secretsProbeDumpHelperMode {
		switch {
		case len(os.Args) == 3:
			os.Exit(writeHookDumpHashes(os.Args[2], os.Environ()))
		case runtime.GOOS == "windows" && len(os.Args) == 6:
			facts := windowsShellProbeFacts(os.Args[3], os.Args[4], os.Args[5])
			os.Exit(writeHookDumpHashes(os.Args[2], os.Environ(), facts))
		}
	}
	os.Exit(m.Run())
}

func hookDumpSettingsJSON(dumpFile string) string {
	cmd := hookDumpCommand(runtime.GOOS, os.Args[0], dumpFile)
	payload := hookSettings{
		Hooks: map[string][]hookMatcherGroup{
			"SessionStart": {{
				Matcher: "",
				Hooks: []hookCommand{{
					Type:    "command",
					Command: cmd,
					Timeout: 10,
				}},
			}},
		},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		panic(fmt.Sprintf("hookDumpSettingsJSON: marshal: %v", err))
	}
	return string(b)
}

func hookDumpCommand(platform, helper, dumpFile string) string {
	if platform == "windows" {
		// The hook is already a Git bash process. Pass only shell-provided paths as
		// quoted arguments; the helper records booleans derived from them, never
		// the paths themselves. cygpath's / is that running bash's MSYS root.
		return shellQuoteSingle(helper) + " " + shellQuoteSingle(secretsProbeDumpHelperMode) + " " + shellQuoteSingle(dumpFile) +
			` "$SHELL" "$BASH" "$(cygpath -w /)"`
	}

	// $1 is the dump file path, passed as a bash -c positional argument
	// (never interpolated into the script string) so a path containing a
	// shell metacharacter cannot affect parsing of the script itself.
	script := `while IFS= read -r -d "" kv; do ` +
		`n="${kv%%=*}"; v="${kv#*=}"; ` +
		`h=$(printf %s "$v" | shasum -a 256 | cut -d" " -f1); ` +
		`printf "%s=%s\n" "$n" "$h"; ` +
		`done < <(env -0) > "$1"`
	return "bash -c " + shellQuoteSingle(script) + " _ " + shellQuoteSingle(dumpFile)
}

type hookSettings struct {
	Hooks map[string][]hookMatcherGroup `json:"hooks"`
}

type hookMatcherGroup struct {
	Matcher string        `json:"matcher"`
	Hooks   []hookCommand `json:"hooks"`
}

type hookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

func shellQuoteSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func writeHookDumpHashes(path string, env []string, shellFacts ...windowsShellFacts) int {
	hashes, err := hashEnv(env)
	if err != nil {
		fmt.Fprintf(os.Stderr, "peer secrets probe: hash environment: %v\n", err)
		return 1
	}
	var dump strings.Builder
	if len(shellFacts) > 0 && shellFacts[0].recorded {
		fmt.Fprintf(&dump, "%sshell_equals_hook_shell=%t\n", secretsProbeFactPrefix, shellFacts[0].shellEqualsHook)
		fmt.Fprintf(&dump, "%sshell_under_git_for_windows_root=%t\n", secretsProbeFactPrefix, shellFacts[0].shellUnderGitForWindowsRoot)
	}
	for _, name := range measuredNames(hashes) {
		dump.WriteString(name)
		dump.WriteByte('=')
		dump.WriteString(hashes[name])
		dump.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(dump.String()), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "peer secrets probe: write hash dump %q: %v\n", path, err)
		return 1
	}
	return 0
}

type secretsProbeRun struct {
	name       string
	ranHook    bool
	hashes     map[string]string // NAME -> hex(sha256(VALUE))
	shellFacts windowsShellFacts
	argv       []string
	runErr     error
	stderr     string
}

func (r secretsProbeRun) hasName(name string) bool {
	_, ok := r.hashes[name]
	return ok
}

func (r secretsProbeRun) debug() string {
	return fmt.Sprintf("argv=%q err=%v stderr=%s", r.argv, r.runErr, probeTruncate(r.stderr, 800))
}

func runHookDumpProbe(t *testing.T, name string, env []string) secretsProbeRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), probeWallClock)
	defer cancel()

	dumpDir := t.TempDir()
	dumpFile := filepath.Join(dumpDir, secretsProbeDumpFilename)
	settingsJSON := hookDumpSettingsJSON(dumpFile)

	args := []string{
		"--print",
		"--model", secretsProbeModel,
		"--permission-mode", "plan",
		"--disallowedTools=" + disallowedTools,
		"--settings", settingsJSON,
	}
	args = append(args, toolClosureArgs()...)
	args = append(args, "Reply with the single word OK.")

	cmd := exec.CommandContext(ctx, "claude", args...)
	cmd.Dir = t.TempDir()
	cmd.Env = env
	var stderr strings.Builder
	cmd.Stderr = &stderr
	_, runErr := cmd.Output()

	run := secretsProbeRun{name: name, argv: args, runErr: runErr, stderr: stderr.String()}

	dump, ok := readHookDump(dumpFile)
	run.ranHook = ok
	run.hashes = dump.hashes
	run.shellFacts = dump.shellFacts
	t.Logf("leg %s: ranHook=%v name_count=%d dump_file=%s", name, run.ranHook, len(run.hashes), dumpFile)
	return run
}

func readDumpHashes(path string) (map[string]string, bool) {
	dump, ok := readHookDump(path)
	return dump.hashes, ok
}

type hookDump struct {
	hashes     map[string]string
	shellFacts windowsShellFacts
}

func readHookDump(path string) (hookDump, bool) {
	f, err := os.Open(path)
	if err != nil {
		return hookDump{}, false
	}
	defer f.Close()
	dump := hookDump{hashes: make(map[string]string)}
	var sawShellEquals, sawShellUnderGitRoot bool
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, secretsProbeFactPrefix) {
			key, value, ok := strings.Cut(strings.TrimPrefix(line, secretsProbeFactPrefix), "=")
			if !ok {
				continue
			}
			parsed, err := strconv.ParseBool(value)
			if err != nil {
				continue
			}
			switch key {
			case "shell_equals_hook_shell":
				dump.shellFacts.shellEqualsHook = parsed
				sawShellEquals = true
			case "shell_under_git_for_windows_root":
				dump.shellFacts.shellUnderGitForWindowsRoot = parsed
				sawShellUnderGitRoot = true
			}
			continue
		}
		name, hash, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		dump.hashes[name] = hash
	}
	dump.shellFacts.recorded = sawShellEquals && sawShellUnderGitRoot
	return dump, true
}

type windowsShellFacts struct {
	recorded                    bool
	shellEqualsHook             bool
	shellUnderGitForWindowsRoot bool
}

func windowsShellProbeFacts(shell, hookShell, gitRoot string) windowsShellFacts {
	normalizedShell := normalizeWindowsMSYSPath(shell, gitRoot)
	normalizedHookShell := normalizeWindowsMSYSPath(hookShell, gitRoot)
	return windowsShellFacts{
		recorded:                    true,
		shellEqualsHook:             normalizedShell != "" && normalizedShell == normalizedHookShell,
		shellUnderGitForWindowsRoot: windowsPathUnderGitRoot(shell, gitRoot),
	}
}

func normalizeWindowsMSYSPath(value, gitRoot string) string {
	normalized := normalizeWindowsPath(value)
	root := normalizeWindowsPath(gitRoot)
	if root != "" && (normalized == root || strings.HasPrefix(normalized, root+"/")) {
		normalized = strings.TrimPrefix(normalized, root)
	}
	if normalized == "." {
		return ""
	}
	return normalized
}

func windowsPathUnderGitRoot(value, gitRoot string) bool {
	normalized := normalizeWindowsPath(value)
	root := normalizeWindowsPath(gitRoot)
	if normalized == "" || root == "" {
		return false
	}
	if strings.HasPrefix(normalized, "/") {
		// A Git-bash absolute path is rooted at the same MSYS root that cygpath
		// just reported. It has no drive letter, so compare it as root-relative.
		return true
	}
	return normalized == root || strings.HasPrefix(normalized, root+"/")
}

func normalizeWindowsPath(value string) string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	normalized = strings.ReplaceAll(normalized, "\\", "/")
	normalized = path.Clean(normalized)
	normalized = strings.TrimSuffix(normalized, ".exe")
	return strings.TrimSuffix(normalized, "/")
}

func validateWindowsShellAttribution(facts windowsShellFacts) error {
	if !facts.recorded || !facts.shellEqualsHook {
		return fmt.Errorf("the measured dump did not record shell_equals_hook_shell=true (recorded=%t, equals=%t)",
			facts.recorded, facts.shellEqualsHook)
	}
	return nil
}
