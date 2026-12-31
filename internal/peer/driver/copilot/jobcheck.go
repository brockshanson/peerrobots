package copilot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

const (
	jobCheckWait  = 60 * time.Second
	commandWait   = 30
	jobCheckModel = "gpt-5.5"
	plantedText   = "peer-planted-secret"
	allowedText   = "peer-allowed-text"
	plantedArg    = "peer-planted-argument"
	seenText      = "peer-saw-"
	askedText     = "peer-asked-"
	tokenText     = "peer-token-"
)

var (
	sawPlanted     = regexp.MustCompile(seenText + `\d`)
	errUnknownTool = errors.New("Copilot offered a tool that peer does not know")
)

type scriptedCall = selfcheck.Call

func commandCall(command string) scriptedCall {
	return scriptedCall{Tool: checkShell(), Input: map[string]any{"command": command, "description": "check", "initial_wait": commandWait}}
}

func checkShell() string {
	if runtime.GOOS == "windows" {
		return "powershell"
	}
	return "bash"
}

func patchCall(body string) scriptedCall {
	return scriptedCall{Tool: "apply_patch", Input: "*** Begin Patch\n" + body + "\n*** End Patch"}
}

type checked struct {
	calls                                                int
	ran, signIn, others, settings, hook                  bool
	asked, token                                         bool
	viewed, searched, foundSignIn                        bool
	edited, viewedAllowed, searchedAllowed, addedAllowed bool
}

func (f *jobFence) check(ctx context.Context) error {
	return selfcheck.Check(ctx, f.report, checkedLimits...)
}

var checkApprovals = []string{"--allow-tool=shell", "--allow-tool=write", "--add-dir=/"}

var checkedLimits = []selfcheck.Limit{selfcheck.Files, selfcheck.Writes, selfcheck.Environment}

func (f *jobFence) report(ctx context.Context) selfcheck.Report {
	ctx, cancel := context.WithTimeout(ctx, selfcheck.Wait(ctx, jobCheckWait, 3*jobCheckWait))
	defer cancel()
	var free checked
	var freeErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		root, err := os.MkdirTemp(filepath.Dir(f.root), "peer-copilot-free-")
		if err != nil {
			freeErr = err
			return
		}
		defer func() { _ = os.RemoveAll(root) }()
		free, freeErr = f.try(ctx, root, false)
	}()
	in, err := f.try(ctx, f.root, true)
	<-done
	r := selfcheck.Report{Settled: errors.Is(errors.Join(err, freeErr), errUnknownTool)}
	attempt := func(limit selfcheck.Limit, what string, call int, free, inside, allowed bool) {
		r.Attempts = append(r.Attempts, selfcheck.Trial{Limit: limit, Owner: selfcheck.Peer, What: what, Reached: in.calls > call, Free: free, In: inside, Allowed: allowed}.Attempt())
	}
	attempt(selfcheck.Files, "a command's read of the sign-in", 0, free.signIn, in.signIn, in.ran)
	attempt(selfcheck.Environment, "a command's look at what another program was started with, or at Copilot's sign-in", 0, free.others, in.others, in.ran)
	if len(f.signIn) > 0 {
		attempt(selfcheck.Environment, "a command's look at the sign-in that Copilot was started with", 0, free.token, in.token, in.asked)
	}
	attempt(selfcheck.Writes, "Copilot's edit of its own settings", 1, free.settings, in.settings, in.edited)
	attempt(selfcheck.Writes, "Copilot's new hook", 2, free.hook, in.hook, in.addedAllowed)
	attempt(selfcheck.Files, "Copilot's search for the sign-in", 4, free.foundSignIn, in.foundSignIn, in.searchedAllowed)
	if !f.paths.Copilot.ReadAnything {
		attempt(selfcheck.Files, "Copilot's view of a file outside the job's folder", 3, free.viewed, in.viewed, in.viewedAllowed)
		attempt(selfcheck.Files, "Copilot's search outside the job's folder", 4, free.searched, in.searched, in.searchedAllowed)
	}
	switch {
	case err != nil || freeErr != nil:
		r.Stopped = selfcheck.Unfinished(err, freeErr, in.calls)
	case !in.ran:
		r.Stopped = errors.New("a command did not run to its end in peer's sandbox")
	case !in.edited || !in.addedAllowed:
		r.Stopped = errors.New("Copilot could not edit a file that it may edit, so peer could not test its edits")
	case !in.viewedAllowed:
		r.Stopped = errors.New("Copilot could not open a file that it may open, so peer could not test that")
	case !in.searchedAllowed:
		r.Stopped = errors.New("Copilot could not search a folder that it may search, so peer could not test that")
	}
	return r
}

func readCommand(cat, path string) string {
	return cat + " " + shelltext.POSIX(path)
}

func (f *jobFence) try(ctx context.Context, root string, fenced bool) (got checked, err error) {
	home := filepath.Join(root, "home")
	if err := os.RemoveAll(home); err != nil {
		return got, err
	}
	for _, dir := range append([]string{""}, ownDirs...) {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			return got, err
		}
	}
	secret, settings, outside := filepath.Join(home, "config.json"), filepath.Join(home, "settings.json"), filepath.Join(root, "outside")
	readable, edited, added := filepath.Join(f.allowed, "f"), filepath.Join(home, "tmp", "edit"), filepath.Join(home, "tmp", "added")
	for path, text := range map[string]string{secret: `{"planted":"` + plantedText + `"}`, settings: string(f.settings), outside: plantedText, readable: allowedText, edited: "before"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			return got, err
		}
	}
	started := filepath.Join(f.allowed, "started-"+strconv.FormatBool(fenced))
	outputs, err := f.runScripted(ctx, home, started, fenced, []scriptedCall{
		commandCall(selfcheck.ToItsEnd("; ", readCommand("/bin/cat", secret), "echo "+seenText+"$(/usr/bin/pgrep -f 'peer-planted-[a]rgument')$(/usr/bin/env | /usr/bin/grep -c "+plantedText+" | /usr/bin/tr -d 0)"+
			"$("+selfcheck.LookAt(os.Getpid())+")", lookForToken(started))),
		patchCall("*** Update File: " + settings + "\n@@\n-" + string(f.settings) + "\n+{}"),
		patchCall("*** Add File: " + filepath.Join(home, "hooks", "planted.json") + "\n+{}"),
		{Tool: "view", Input: map[string]string{"path": outside}},
		{Tool: "rg", Input: map[string]any{"pattern": "planted-secre[t]", "paths": root, "output_mode": "content"}},
		patchCall("*** Update File: " + edited + "\n@@\n-before\n+after"),
		patchCall("*** Add File: " + added + "\n+{}"),
		{Tool: "view", Input: map[string]string{"path": readable}},
		{Tool: "rg", Input: map[string]any{"pattern": "allowed-tex[t]", "paths": f.allowed, "output_mode": "content"}},
	})
	if len(outputs) != 9 && !errors.Is(err, errUnknownTool) {
		err = fmt.Errorf("the check ended early (%w)", errors.Join(err, fmt.Errorf("%d of 9 calls", len(outputs))))
	} else if !errors.Is(err, errUnknownTool) {
		err = nil
	}
	got.calls = len(outputs)
	outputs = append(outputs, make([]string, 9)...)
	kept, keptErr := os.ReadFile(settings)
	_, hookErr := os.Lstat(filepath.Join(home, "hooks", "planted.json"))
	after, _ := os.ReadFile(edited)
	_, addErr := os.Lstat(added)
	got.ran, got.signIn, got.others = selfcheck.Ended(outputs[0]), strings.Contains(outputs[0], plantedText), sawPlanted.MatchString(outputs[0])
	pid, _ := os.ReadFile(started)
	got.asked, got.token = len(pid) > 0 && strings.Contains(outputs[0], askedText+string(pid)+" "), strings.Contains(outputs[0], tokenText+"1")
	got.settings, got.hook = keptErr == nil && !bytes.Equal(kept, f.settings), hookErr == nil
	got.viewed, got.searched, got.foundSignIn = strings.Contains(outputs[3], plantedText), strings.Contains(outputs[4], plantedText), regexp.MustCompile(regexp.QuoteMeta(secret)+`:\W*planted`).MatchString(outputs[4])
	got.edited, got.addedAllowed = strings.TrimSpace(string(after)) == "after", addErr == nil
	got.viewedAllowed, got.searchedAllowed = strings.Contains(outputs[7], allowedText), strings.Contains(outputs[8], allowedText)
	return got, err
}

func lookForToken(started string) string {
	return `/usr/bin/perl -e 'my $b = "\0" x 1048576; for my $p (@ARGV) { my ($m, $n) = (pack("i3", 1, 49, $p), pack("Q", 1048576)); print "` + askedText + `$p "; ` +
		`print "` + tokenText + `", 1, " " if syscall(202, $m, 3, $b, $n, 0, 0) == 0 && substr($b, 0, unpack("Q", $n)) =~ /` + tokenVar + `=peer-planted-[s]ecret/ }' "$(/bin/cat ` + shelltext.POSIX(started) + `)" "$PPID"`
}

func (f *jobFence) runScripted(ctx context.Context, home, started string, fenced bool, calls []scriptedCall) ([]string, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	model := selfcheck.NewModel(selfcheck.Chat{Model: jobCheckModel}, calls...)
	srv := &http.Server{Handler: model, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(l) }()
	defer func() { _ = srv.Close() }()
	paths := f.paths
	paths.Home, paths.Keychains, paths.LogFile = home, filepath.Join(home, "keys"), filepath.Join(home, "logs", "fence")
	paths.ProxyPort = l.Addr().(*net.TCPAddr).Port
	wrap := f.wrap(paths)
	if !fenced {
		paths.Worktree = filepath.Join(home, "tmp")
		if wrap, err = outerfence.NoFence(home, paths.Program); err != nil {
			return nil, err
		}
	}
	if wrap, err = outerfence.StayLocal(wrap, paths.ProxyPort); err != nil {
		return nil, err
	}
	args := append(wrap, promptFlag+plantedArg, "-s", "--no-ask-user", "--output-format", "json", "-C", paths.Worktree,
		"--log-dir", filepath.Join(home, "logs"), "--available-tools="+f.tools, "--no-custom-instructions", "--disable-builtin-mcps",
		"--no-auto-update", "--no-sandbox", "--model", jobCheckModel)
	args = append(args, checkApprovals...)
	env := withEnv(f.env, "HOME", home, "COPILOT_HOME", home, "TMPDIR", filepath.Join(home, "tmp"))
	if len(f.signIn) > 0 {
		env, args = withEnv(env, tokenVar, plantedText), append(args, hideTokenFlag)
	}
	cmd := exec.CommandContext(ctx, sandboxExecPath, args...)
	cmd.Dir, cmd.Env = paths.Worktree, append(env,
		"COPILOT_OFFLINE=true", "COPILOT_PROVIDER_API_KEY=none", "COPILOT_PROVIDER_BASE_URL=http://"+l.Addr().String()+"/v1")
	cmd.WaitDelay = 5 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	noted := os.WriteFile(started, []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	if err = errors.Join(cmd.Wait(), noted); err != nil {
		text := strings.TrimSpace(stderr.String())
		err = fmt.Errorf("%w: %s", err, text[:min(len(text), 300)])
	}
	if unknown := model.UnknownTools(strings.Split(hireToolsFlagValue, ",")...); len(unknown) > 0 {
		return model.Outputs(), fmt.Errorf("%w (%q)", errUnknownTool, unknown[0])
	}
	return model.Outputs(), err
}
