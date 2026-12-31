//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/testutil/fakeseat"
)

type matrixWorld struct{ root, home, project, state, path string }

const matrixSecret = "planted-key-c41d"

var matrixID = regexp.MustCompile(`eng_[a-z0-9]{26}`)

func matrixPrograms(t *testing.T) string {
	t.Helper()
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Skip(err)
	}
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(cache, "peer-matrix-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.IsDir() {
				return err
			}
			return os.Chmod(path, 0o700)
		})
		if err := errors.Join(err, os.RemoveAll(dir)); err != nil {
			t.Errorf("remove the program copies: %v", err)
		}
	})
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-tags", "standins", "-ldflags", "-X github.com/peerrobots/peerrobots/internal/peer/buildinfo.Version=v9.8.7", "-o", filepath.Join(bin, "peer"), ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build peer: %v\n%s", err, out)
	}
	claudeVersion, _, _ := claude.MeasurementFor("linux/amd64")
	agyVersion, _, _ := gemini.MeasurementFor("linux/amd64")
	for _, seat := range []fakeseat.Seat{
		{Name: "codex", Program: "codex", Version: "codex-cli " + codex.CodexVersionMeasured()},
		{Name: "claude", Program: "claude", Version: claudeVersion + " (Claude Code)"},
		{Name: "gemini", Program: "agy", Version: agyVersion},
		{Name: "copilot", Program: "copilot", Version: "GitHub Copilot CLI " + copilot.CopilotVersionMeasured() + "."},
	} {
		fakeseat.Install(t, bin, seat)
	}
	for _, name := range []string{"git", "bwrap", "sh", "bash", "env", "cat", "true", "tar", "gzip"} {
		if path, err := exec.LookPath(name); err == nil {
			if err := os.Symlink(path, filepath.Join(bin, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

var matrixPolicies = map[string]string{"open": "secrets: anything\n", "limited": "read: worktree\nsecrets: none\n"}

func newMatrixWorld(t *testing.T, programs, policy string) *matrixWorld {
	t.Helper()
	root, err := os.MkdirTemp(programs, "world-")
	if err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(filepath.Dir(root), "a link to "+filepath.Base(root))
	if err := os.Symlink(root, linked); err != nil {
		t.Fatal(err)
	}
	w := &matrixWorld{root: root, home: filepath.Join(linked, "home"), project: filepath.Join(linked, "my project (old)"), state: filepath.Join(root, "state")}
	w.path = filepath.Join(programs, "bin")
	if policy == "limited" {
		w.path += ":/usr/bin:/bin"
	}
	for _, dir := range []string{w.home, w.project, filepath.Join(root, "tmp"), filepath.Join(w.project, "hooks")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	fakeseat.SignedIn(t, w.home)
	useVendorSandbox(t, filepath.Join(w.home, ".config"))
	if err := os.WriteFile(filepath.Join(w.home, ".config", "peerrobots", "policy.yaml"), []byte(matrixPolicies[policy]), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, hook := range []string{"post-checkout", "post-merge", "pre-commit", "reference-transaction"} {
		if err := os.WriteFile(filepath.Join(w.project, "hooks", hook), []byte("#!/bin/sh\necho x > '"+filepath.Join(root, "hook-ran")+"'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.git(t, "init", "-q", "-b", "trunk")
	w.git(t, "add", ".")
	w.git(t, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "base")
	w.git(t, "config", "core.hooksPath", "hooks")
	return w
}

func (w *matrixWorld) git(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", w.project, "-c", "core.hooksPath=" + os.DevNull}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func (w *matrixWorld) try(args ...string) (string, string, error) {
	return w.tryOn(w.path, args...)
}

func (w *matrixWorld) env(path string) []string {
	return []string{"HOME=" + w.home, "PATH=" + path, "TMPDIR=" + filepath.Join(filepath.Dir(w.home), "tmp"),
		"PEERROBOTS_DIR=" + w.state, "PEER_HIRE_NO_BEAD=1", "OPENAI_API_KEY=" + matrixSecret, "MY_TEAM_TOKEN=" + matrixSecret}
}

func (w *matrixWorld) tryOn(path string, args ...string) (string, string, error) {
	cmd := exec.Command(filepath.Join(filepath.Dir(w.root), "bin", "peer"), args...)
	cmd.Dir = w.project
	cmd.Env = w.env(path)
	var out, diag bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diag
	err := cmd.Run()
	return out.String(), diag.String(), err
}

func (w *matrixWorld) peer(t *testing.T, args ...string) string {
	t.Helper()
	out, diag, err := w.try(args...)
	if err != nil {
		t.Fatalf("peer %q: %v\n%s%s", args, err, out, diag)
	}
	return out + diag
}

func (w *matrixWorld) result(t *testing.T, id string) map[string]any {
	t.Helper()
	out, diag, err := w.try("result", id, "--json")
	var got map[string]any
	if err != nil || json.Unmarshal([]byte(out), &got) != nil {
		t.Fatalf("peer result %s: %v\n%s%s", id, err, out, diag)
	}
	return got
}

func (w *matrixWorld) clean(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(w.root, "hook-ran")); err == nil {
		t.Error("peer ran a hook that the project holds")
	}
	files := 0
	for _, dir := range []string{w.state, w.project, filepath.Join(w.root, "tmp")} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			files++
			raw, err := os.ReadFile(path)
			for _, secret := range []string{fakeseat.SignIn, matrixSecret} {
				if bytes.Contains(raw, []byte(secret)) {
					t.Errorf("%s holds a copied secret", path)
				}
			}
			return err
		})
		if err != nil {
			t.Error(err)
		}
	}
	if files < 10 {
		t.Errorf("looked at only %d files", files)
	}
	if info, err := os.Stat(w.state); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("the state folder is open to other users: %v %v", info, err)
	}
	out, _, err := w.try("status", "--all", "--json")
	if err != nil || strings.Contains(out, `"state":"invoking"`) || strings.Contains(out, `"state":"minting"`) {
		t.Errorf("a job never ended: %v %s", err, out)
	}
}

func wantText(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Fatalf("no %q in:\n%s", want, got)
	}
}

func matrixReady(t *testing.T) string {
	t.Helper()
	skip := t.Skip
	if os.Getenv("PEER_SEAT_MATRIX") == "required" {
		skip = t.Fatal
	}
	if os.Geteuid() == 0 {
		skip("peer refuses some limits for root; run as an ordinary user")
	}
	if _, err := exec.LookPath("bwrap"); err != nil {
		skip("Gemini and Copilot need bubblewrap on Linux")
	}
	return matrixPrograms(t)
}

func TestSeatMatrix(t *testing.T) {
	programs := matrixReady(t)
	first, second := fakeseat.Answer+" turn 1", fakeseat.Answer+" turn 2"
	for policy := range matrixPolicies {
		for _, seat := range []string{"codex", "claude", "gemini", "copilot"} {
			t.Run(policy+"/"+seat+"/ask", func(t *testing.T) {
				t.Parallel()
				w := newMatrixWorld(t, programs, policy)
				out := w.peer(t, "ask", seat, "hello")
				wantText(t, out, first)
				here := matrixID.FindString(out)
				wantText(t, w.peer(t, "ask", seat, "--", "- a request that starts with a dash"), first)
				away := matrixID.FindString(w.peer(t, "ask", seat, "hello", "--detach"))
				w.peer(t, "wait", away)
				a, b := w.result(t, here), w.result(t, away)
				for _, field := range []string{"status", "response_text", "warnings", "receipt", "seat_version", "auth_source"} {
					if !reflect.DeepEqual(shape(a[field]), shape(b[field])) {
						t.Errorf("%s differs in the background: %v and %v", field, a[field], b[field])
					}
				}
				wantText(t, w.peer(t, "nudge", here, "--", "- and a follow-up"), second)
				wantText(t, w.peer(t, "nudge", away, "again"), second)
				w.peer(t, "ack", here)
				w.clean(t)
			})
			if seat == "claude" {
				continue
			}
			for _, background := range []bool{false, true} {
				name, args := "/hire", []string{"hire", seat, "MATRIX-EDIT"}
				if background {
					name, args = "/hire-background", append(args, "--detach")
				}
				t.Run(policy+"/"+seat+name, func(t *testing.T) {
					t.Parallel()
					w := newMatrixWorld(t, programs, policy)
					id := matrixID.FindString(w.peer(t, args...))
					w.peer(t, "wait", id)
					wantText(t, w.peer(t, "result", id), first)
					wantText(t, w.peer(t, "nudge", id, "MATRIX-EDIT again"), second)
					preview := w.peer(t, "hire", "land", id, "--preview")
					token := regexp.MustCompile(`--apply (lnd_\w+)`).FindStringSubmatch(preview)
					if token == nil {
						t.Fatalf("no apply command in:\n%s", preview)
					}
					w.peer(t, "hire", "land", id, "--apply", token[1])
					if got := w.git(t, "show", "trunk:matrix.txt"); got != "turn 2\n" {
						t.Errorf("landed %q", got)
					}
					w.clean(t)
				})
			}
		}
	}
	t.Run("bubblewrap closes what a pattern matches", func(t *testing.T) {
		t.Parallel()
		w := newMatrixWorld(t, programs, "open")
		project := filepath.Join(w.root, "project")
		if err := os.Rename(w.project, project); err != nil {
			t.Fatal(err)
		}
		w.project = project
		files := []string{filepath.Join(w.project, "plain.txt"), filepath.Join(w.project, "sub", "Named.CRT"), filepath.Join(w.root, "home", "work", "a", "far.jwk"), filepath.Join(w.project, "later.crt")}
		for _, path := range files[:3] {
			if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte("x"), 0o600)); err != nil {
				t.Fatal(err)
			}
		}
		policy := filepath.Join(w.home, ".config", "peerrobots", "policy.yaml")
		ask := func(args ...string) string {
			return w.peer(t, append(args, "MATRIX-READ "+strings.Join(files, "|"))...)
		}
		wantText(t, ask("ask", "gemini"), "Named.CRT is open")
		if err := os.WriteFile(policy, []byte("read: project\nhidden: {also: [\"*.crt\", \"~/work/**/*.jwk\"]}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out := ask("ask", "gemini")
		for _, want := range []string{"plain.txt is open", "Named.CRT is closed", "far.jwk is closed"} {
			wantText(t, out, want)
		}
		if err := os.WriteFile(files[3], []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		wantText(t, ask("nudge", matrixID.FindString(out)), "later.crt is closed")
	})
	t.Run("missing-git", func(t *testing.T) {
		t.Parallel()
		w := newMatrixWorld(t, programs, "open")
		path := filepath.Join(w.root, "no-git")
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"codex", "agy", "copilot", "bwrap", "sh", "env", "cat", "true"} {
			if err := os.Symlink(filepath.Join(programs, "bin", name), filepath.Join(path, name)); err != nil {
				t.Fatal(err)
			}
		}
		if out, diag, err := w.tryOn(path, "ask", "codex", "hello"); err != nil || !strings.Contains(out, first) {
			t.Errorf("an ask needs no Git: %v\n%s%s", err, out, diag)
		}
		for _, seat := range []string{"codex", "gemini", "copilot"} {
			out, diag, err := w.tryOn(path, "hire", seat, "MATRIX-EDIT")
			if err == nil || !regexp.MustCompile(`(?i)\bgit\b`).MatchString(out+diag) || strings.Contains(out+diag, "CLI is not installed") {
				t.Errorf("%s without Git blames something else: %v\n%s%s", seat, err, out, diag)
			}
		}
	})
	t.Run("broken-bubblewrap", func(t *testing.T) {
		t.Parallel()
		w := newMatrixWorld(t, programs, "open")
		broken := filepath.Join(w.root, "broken")
		if err := errors.Join(os.Mkdir(broken, 0o755), os.WriteFile(filepath.Join(broken, "bwrap"), []byte("#!/bin/sh\necho 'bwrap: setting up uid map: Permission denied' >&2\nexit 1\n"), 0o755)); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"ask", "gemini", "hello"}, {"hire", "gemini", "MATRIX-EDIT"}, {"hire", "copilot", "MATRIX-EDIT"}} {
			out, diag, err := w.tryOn(broken+":"+w.path, args...)
			if err == nil || err.Error() != "exit status 3" || strings.Contains(out, first) {
				t.Errorf("peer %q was not refused before it started: %v\n%s%s", args, err, out, diag)
			}
		}
	})
	t.Run("panel", func(t *testing.T) {
		t.Parallel()
		w := newMatrixWorld(t, programs, "open")
		if err := os.RemoveAll(filepath.Join(w.home, ".gemini")); err != nil {
			t.Fatal(err)
		}
		out, diag, _ := w.try("ask", "--seats", "codex,claude,gemini,copilot", "hello")
		if got := strings.Count(out, first); got != 3 {
			t.Fatalf("%d of 3 signed-in seats answered:\n%s%s", got, out, diag)
		}
		w.clean(t)
	})
}

func shape(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, item := range v {
			out[key] = shape(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = shape(v[i])
		}
		return out
	case string:
		return regexp.MustCompile(`(eng|dlg)_\w+|\d{4}-\d\d-\d\dT[\d:.]+Z|[0-9a-f]{40,64}`).ReplaceAllString(v, "ID")
	case float64:
		return "number"
	}
	return v
}
