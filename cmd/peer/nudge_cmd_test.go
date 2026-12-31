package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	codexdriver "github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

type cliUnsupportedResume struct {
	*codexdriver.Driver
	calls int
}

func (*cliUnsupportedResume) ResumeUnsupported() bool { return true }

func TestRunNudgeBriefFileAndStdin(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stdin string
		args  func(string) []string
		want  string
	}{
		{
			name:  "stdin",
			stdin: "message from stdin",
			args:  func(string) []string { return []string{"eng_nudge_brief", "-"} },
			want:  "message from stdin",
		},
		{
			name: "brief-file",
			args: func(p string) []string { return []string{"eng_nudge_brief", "--brief-file", p} },
			want: "message from file",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, envelopeRoot, _ := resultFixture(t, "eng_nudge_brief", registry.StateIdle,
				fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "first"})
			resumed, err := envelope.ReadTurn(envelopeRoot, "eng_nudge_brief", 1)
			if err != nil {
				t.Fatal(err)
			}
			path := ""
			if tc.name == "brief-file" {
				path = filepath.Join(t.TempDir(), "message.txt")
				if err := os.WriteFile(path, []byte(tc.want), 0600); err != nil {
					t.Fatal(err)
				}
			}
			old := runNudgeEngagement
			t.Cleanup(func() { runNudgeEngagement = old })
			got := ""
			runNudgeEngagement = func(_ context.Context, id, message string, _ engage.NudgeOptions) (*engage.AskResult, error) {
				if id != "eng_nudge_brief" {
					t.Fatalf("id = %q", id)
				}
				got = message
				return &engage.AskResult{EngagementID: id, Envelope: resumed}, nil
			}
			stdout, stderr := withFakeStdio(t, t.TempDir(), tc.stdin)
			code := runNudge(tc.args(path), stdout, stderr)
			if code != exitOK || got != tc.want {
				t.Fatalf("code=%d message=%q want=%q stderr=%s", code, got, tc.want, readFile(t, stderr.Name()))
			}
		})
	}
}

func (d *cliUnsupportedResume) Resume(ctx context.Context, e *driver.Engagement, message string) (*envelope.Envelope, error) {
	d.calls++
	return d.Driver.Resume(ctx, e, message)
}

func TestRunNudge_UnsupportedResumeDriverHasNoEffects(t *testing.T) {
	const id = "eng_nudge_cli_codex"
	const body = "original captured body\n"
	registryRoot, envelopeRoot, _ := resultFixture(t, id, registry.StateIdle, fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: body})
	state := filepath.Dir(registryRoot)
	t.Setenv("PEERROBOTS_DIR", state)
	continuation := "thread-before"
	row, err := registry.Update(registryRoot, id, func(row *registry.Row) error {
		row.Turns = 1
		row.ModelRequested = "gpt-6.1-terra"
		row.Continuation = &registry.ContinuationRef{Kind: "thread", ID: &continuation, Scope: envelope.ScopeAnySession}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// A regression must never fall through to an installed provider or profile.
	tools := t.TempDir()
	t.Setenv("HOME", tools)
	t.Setenv("USERPROFILE", tools)
	t.Setenv("CODEX_HOME", filepath.Join(tools, "codex-home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tools, "config"))
	if _, err := registry.TrustAll(registryRoot); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(tools, "unexpected-provider-call")
	binary := filepath.Join(tools, "offline-codex")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf called > '"+marker+"'\nexit 97\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config, err := seatpaths.ConfigPath(os.Getenv, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := seatpaths.Write(config, map[string]string{"codex": binary}); err != nil {
		t.Fatal(err)
	}

	inventory := func() map[string]string {
		files := map[string]string{}
		err := filepath.WalkDir(state, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(state, path)
			if err != nil {
				return err
			}
			if entry.IsDir() {
				files[rel] = fmt.Sprintf("directory %s", info.Mode())
				return nil
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("unexpected fixture entry %s", path)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			files[rel] = fmt.Sprintf("%s %d %x", info.Mode(), info.ModTime().UnixNano(), sha256.Sum256(data))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	before := inventory()
	old := runNudgeEngagement
	t.Cleanup(func() { runNudgeEngagement = old })
	var selected *cliUnsupportedResume
	var actualResult *engage.AskResult
	var actualError error
	runNudgeEngagement = func(ctx context.Context, engagementID, message string, opts engage.NudgeOptions) (*engage.AskResult, error) {
		opts.ResolveLauncher = func(seat, model, effort string, getenv func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
			launcher, resolved, resolvedEffort, err := askseat.ResolveLauncher(seat, model, effort, getenv, stderr)
			if err != nil {
				return nil, "", "", err
			}
			production, ok := launcher.(*codexdriver.Driver)
			if !ok {
				t.Fatalf("selected %T instead of production Codex", launcher)
			}
			selected = &cliUnsupportedResume{Driver: production}
			return selected, resolved, resolvedEffort, nil
		}
		actualResult, actualError = engage.Nudge(ctx, engagementID, message, opts)
		return actualResult, actualError
	}
	// Output files are outside state: only durable product writes affect inventory.
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runNudge([]string{id, "follow up"}, stdout, stderr); got != exitTransactionError {
		t.Fatalf("exit = %d, want transaction error %d", got, exitTransactionError)
	}
	var unsupported *engage.NudgeResumeUnsupportedError
	if actualResult != nil || !errors.As(actualError, &unsupported) || unsupported.EngagementID != id || unsupported.Seat != "codex" {
		t.Fatalf("expected actual typed pre-reservation refusal: result=%+v error=%v", actualResult, actualError)
	}
	if selected == nil || selected.calls != 0 {
		t.Fatalf("production Resume entered: selected=%+v", selected)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("provider executable entered or marker unreadable: %v", err)
	}
	const want = "peer nudge: could not resume engagement: resume unsupported for recorded agent \"codex\"; start a new peer ask that quotes the prior answer (read it with peer result eng_nudge_cli_codex)\n"
	if got := readFile(t, stderr.Name()); got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
	if got := readFile(t, stdout.Name()); got != "" {
		t.Fatalf("unexpected stdout %q", got)
	}
	if after := inventory(); !reflect.DeepEqual(before, after) {
		t.Fatalf("unsupported resume changed durable reservation/state: before=%v after=%v", before, after)
	}
	persisted, err := registry.Load(registryRoot, id)
	if err != nil || !reflect.DeepEqual(row, persisted) {
		t.Fatalf("recorded row/turn/continuation changed: row=%+v err=%v", persisted, err)
	}
	original, err := envelope.ReadTurn(envelopeRoot, id, 1)
	if err != nil || original == nil || original.Response == nil {
		t.Fatalf("original envelope missing: %+v %v", original, err)
	}
	if got := readFile(t, original.Response.BlobPath); got != body {
		t.Fatalf("original captured body changed: %q", got)
	}
}

func TestRunNudgeUnreadableBriefFileIsAnInputReadFailure(t *testing.T) {
	t.Chdir(t.TempDir())
	out, errFile := withFakeStdio(t, t.TempDir(), "")
	missing := filepath.Join(t.TempDir(), "absent", "message.txt")
	if code := runNudge([]string{"eng_nudge_missing", "--brief-file", missing, "--json"}, out, errFile); code != exitTransactionError {
		t.Fatalf("exit = %d, want %d; stderr=%s", code, exitTransactionError, readFile(t, errFile.Name()))
	}
	if body := readFile(t, out.Name()); !strings.Contains(body, `"input_read_failed"`) || strings.Contains(body, `"usage_error"`) || strings.Contains(body, "engagement_id") {
		t.Fatalf("stdout JSON = %s, want kind input_read_failed and no id", body)
	}
}
