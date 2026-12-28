// completion_cmd_test.go — the completion half.
//
// THE PROOF BAR. "All four shell completions are generated and
// smoke-tested" is ambiguous: "smoke-tested" could mean the file parses
// in the target shell's grammar (rung 1) or that it was SOURCED in a live
// instance of that shell and a completion invocation returned the expected
// candidates (rung 2/3). This file implements the second.
//
// TestCompletionSourcesInALiveShell runs each shell that exists on the
// machine, sources the generated script, drives that shell's own completion
// machinery, and asserts the candidate list contains what it should. Where
// the shell is absent it SKIPS BY NAME. A skip is visible in test output and
// tells the reader exactly which rung went unclimbed on this host; a syntax
// check dressed up as a live run would not.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNudgeCompletionIncludesBriefAndHelp(t *testing.T) {
	candidates := candidatesFor("nudge")
	for _, want := range []string{"--brief-file", "--json", "-h", "--help"} {
		found := false
		for _, candidate := range candidates {
			if candidate == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("nudge completion omits %q: %v", want, candidates)
		}
	}
}

func TestCompletionCoversEveryVerb(t *testing.T) {
	verbs := helpVerbNames()
	for _, shell := range completionShells {
		script, err := completionScript(shell)
		if err != nil {
			t.Fatalf("%s: %v", shell, err)
		}
		for _, v := range verbs {
			if !strings.Contains(script, v) {
				t.Errorf("%s completion omits the verb %q", shell, v)
			}
		}
	}
}

func TestCompletionFlagsAreDocumented(t *testing.T) {
	for verb, flags := range verbFlags {
		body, ok := helpBody(verb)
		if !ok {
			t.Errorf("verb %q has completable flags but no help body", verb)
			continue
		}
		for _, f := range flags {
			if f == "--help" {
				continue
			}
			if !strings.Contains(body, f) {
				t.Errorf("`peer help %s` never mentions %q, but completion offers it", verb, f)
			}
		}
	}
}

func TestCompletionRejectsAnUnknownShell(t *testing.T) {
	dir := t.TempDir()
	stdout, stderr := withFakeStdio(t, dir, "")
	if got := runCompletion([]string{"bahs"}, stdout, stderr); got != exitUsage {
		t.Errorf("exit = %d, want %d", got, exitUsage)
	}
	errOut := readFile(t, stderr.Name())
	if !strings.Contains(errOut, `did you mean "bash"`) {
		t.Errorf("no suggestion for the obvious typo:\n%s", errOut)
	}
}

func TestCompletionWritesToStdoutAtZero(t *testing.T) {
	for _, shell := range completionShells {
		t.Run(shell, func(t *testing.T) {
			dir := t.TempDir()
			stdout, stderr := withFakeStdio(t, dir, "")
			if got := runCompletion([]string{shell}, stdout, stderr); got != exitOK {
				t.Fatalf("exit = %d, want %d (stderr=%q)", got, exitOK, readFile(t, stderr.Name()))
			}
			if out := readFile(t, stdout.Name()); len(out) < 100 {
				t.Errorf("script is %d bytes — suspiciously empty:\n%s", len(out), out)
			}
			if errOut := readFile(t, stderr.Name()); errOut != "" {
				t.Errorf("wrote to stderr: %q", errOut)
			}
		})
	}
}

type liveShellProbe struct {
	shell  string
	bin    string
	script func(completionPath string) string
	args   func(program string) []string
	want   []string
}

var liveShellProbes = []liveShellProbe{
	{
		shell: "bash",
		bin:   "bash",
		script: func(p string) string {
			return "source " + bashQuote(p) + "\n" +
				"COMP_WORDS=(peer sta); COMP_CWORD=1\n" +
				"_peer_complete\n" +
				`printf '%s\n' "${COMPREPLY[@]}"` + "\n"
		},
		args: func(prog string) []string { return []string{"-c", prog} },
		want: []string{"status"},
	},
	{
		shell: "zsh",
		bin:   "zsh",
		// zsh's compadd only works inside a completion context, which a
		// non-interactive `zsh -c` does not have. So this probe asserts
		// the weaker but still-live claim the shell CAN make here: the
		// script parses and defines _peer under zsh's own parser, which
		// is what `eval "$(peer completion zsh)"` needs. Named honestly
		// rather than dressed up as a candidate check.
		script: func(p string) string {
			return "autoload -Uz compinit 2>/dev/null\n" +
				"source " + p + " 2>/dev/null\n" +
				"if (( $+functions[_peer] )); then print PEER_FUNCTION_DEFINED; fi\n"
		},
		args: func(prog string) []string { return []string{"-c", prog} },
		want: []string{"PEER_FUNCTION_DEFINED"},
	},
	{
		shell: "fish",
		bin:   "fish",
		script: func(p string) string {
			return "source " + p + "\n" + `complete -C 'peer sta'` + "\n"
		},
		args: func(prog string) []string { return []string{"-c", prog} },
		want: []string{"status"},
	},
	{
		shell: "powershell",
		bin:   "pwsh",
		script: func(p string) string {
			return ". " + p + "\n" +
				"$r = TabExpansion2 -inputScript 'peer sta' -cursorColumn 8\n" +
				"$r.CompletionMatches | ForEach-Object { $_.CompletionText }\n"
		},
		args: func(prog string) []string { return []string{"-NoProfile", "-Command", prog} },
		want: []string{"status"},
	},
}

var runBashCygpath = func(bash, path string, env []string) (string, error) {
	cmd := exec.Command(bash, "-c", `cygpath -u "$1"`, "_", path)
	cmd.Env = env
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// bashSourcePath makes the test fixture's source path meaningful to the Bash
// selected for the probe. Windows Go emits C:\\... paths, but Bash interprets
// their backslashes as escapes. Ask that Bash to convert the path, because a
// cygpath independently found on PATH may belong to a different environment.
// The pure fallback is deliberately limited to absolute drive-letter paths,
// which are the form t.TempDir produces on Windows.
func bashSourcePath(bash, path string, env []string) string {
	if !isWindowsDrivePath(path) {
		return path
	}
	if converted, err := runBashCygpath(bash, path, env); err == nil && converted != "" {
		return converted
	}
	return windowsPathForBash(path)
}

func liveShellEnv(home string) []string {
	return []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "TERM=dumb"}
}

func isWindowsDrivePath(path string) bool {
	return len(path) >= 3 &&
		((path[0] >= 'a' && path[0] <= 'z') || (path[0] >= 'A' && path[0] <= 'Z')) &&
		path[1] == ':' && (path[2] == '\\' || path[2] == '/')
}

func windowsPathForBash(path string) string {
	if !isWindowsDrivePath(path) {
		return path
	}
	tail := strings.ReplaceAll(path[2:], "\\", "/")
	return "/" + strings.ToLower(path[:1]) + "/" + strings.TrimLeft(tail, "/")
}

// isWindowsSystemBash identifies Windows' bash.exe WSL launcher, which has
// neither Git Bash's path mapping nor a native completion shell to probe.
// Normalize separators so the predicate remains unit-testable on non-Windows
// hosts with a synthetic Windows path.
func isWindowsSystemBash(path, systemRoot string) bool {
	path = strings.TrimRight(strings.ReplaceAll(path, "\\", "/"), "/")
	systemRoot = strings.TrimRight(strings.ReplaceAll(systemRoot, "\\", "/"), "/")
	return systemRoot != "" && strings.EqualFold(path, systemRoot+"/System32/bash.exe")
}

func bashQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func TestWindowsPathForBash(t *testing.T) {
	const windowsPath = `C:\Users\someone\AppData\Local\Temp\peer-completion-bash`
	const want = "/c/Users/someone/AppData/Local/Temp/peer-completion-bash"
	if got := windowsPathForBash(windowsPath); got != want {
		t.Fatalf("windowsPathForBash(%q) = %q, want %q", windowsPath, got, want)
	}
}

func TestBashSourcePathUsesSelectedBashCygpath(t *testing.T) {
	const path = `C:\Users\someone\AppData\Local\Temp\peer-completion-bash`
	orig := runBashCygpath
	var gotBash, gotPath string
	var gotEnv []string
	runBashCygpath = func(bash, input string, env []string) (string, error) {
		gotBash, gotPath = bash, input
		gotEnv = env
		return "/cygdrive/c/Users/someone/AppData/Local/Temp/peer-completion-bash", nil
	}
	t.Cleanup(func() { runBashCygpath = orig })

	const bash = `C:\Program Files\Git\bin\bash.exe`
	const want = "/cygdrive/c/Users/someone/AppData/Local/Temp/peer-completion-bash"
	env := []string{"HOME=/fixture", "PATH=/fixture/bin", "TERM=dumb"}
	if got := bashSourcePath(bash, path, env); got != want {
		t.Fatalf("bashSourcePath(%q, %q) = %q, want %q", bash, path, got, want)
	}
	if gotBash != bash || gotPath != path {
		t.Fatalf("cygpath ran as (%q, %q), want (%q, %q)", gotBash, gotPath, bash, path)
	}
	if strings.Join(gotEnv, "\x00") != strings.Join(env, "\x00") {
		t.Fatalf("cygpath env = %q, want %q", gotEnv, env)
	}
}

func TestIsWindowsSystemBash(t *testing.T) {
	if !isWindowsSystemBash(`C:\Windows\System32\bash.exe`, `C:\Windows`) {
		t.Fatal("System32 bash.exe was not recognized as the WSL launcher")
	}
	if isWindowsSystemBash(`C:\Program Files\Git\bin\bash.exe`, `C:\Windows`) {
		t.Fatal("Git Bash was misclassified as the WSL launcher")
	}
}

func TestCompletionSourcesInALiveShell(t *testing.T) {
	dir := t.TempDir()
	for _, probe := range liveShellProbes {
		t.Run(probe.shell, func(t *testing.T) {
			bin, err := exec.LookPath(probe.bin)
			if err != nil {
				t.Skipf("%s is not installed on this machine (%q not on PATH) — "+
					"the generated script is unverified here; run this test on a host that has it",
					probe.shell, probe.bin)
			}

			if probe.shell == "bash" && runtime.GOOS == "windows" && isWindowsSystemBash(bin, os.Getenv("SystemRoot")) {
				t.Skipf("bash resolves to %q under %%SystemRoot%%\\System32 (the WSL launcher), not a Bash that can source native completion paths", bin)
			}

			script, err := completionScript(probe.shell)
			if err != nil {
				t.Fatalf("generate: %v", err)
			}
			path := filepath.Join(dir, "peer-completion-"+probe.shell)
			if err := os.WriteFile(path, []byte(script), 0o644); err != nil {
				t.Fatalf("write: %v", err)
			}

			env := liveShellEnv(dir)
			if probe.shell == "bash" {
				path = bashSourcePath(bin, path, env)
			}
			cmd := exec.Command(bin, probe.args(probe.script(path))...)
			cmd.Env = env
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s rejected the generated script: %v\n%s", probe.shell, err, out)
			}
			got := string(out)
			for _, want := range probe.want {
				if !strings.Contains(got, want) {
					t.Errorf("%s completion did not produce %q.\n--- shell output ---\n%s", probe.shell, want, got)
				}
			}
		})
	}
}
