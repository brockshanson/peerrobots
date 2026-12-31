package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func writeRawLog(t *testing.T, dir string, lines ...string) string {
	t.Helper()
	logDir := filepath.Join(dir, "events")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, pevent.StreamFile), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return logDir
}

func rawLine(id, typ, ts, payload string) string {
	rec := map[string]interface{}{
		"engagement_id":   id,
		"event_type":      typ,
		"timestamp":       ts,
		"writer_id":       "w1",
		"sequence_number": 1,
		"data":            map[string]interface{}{"note": payload},
	}
	b, err := json.Marshal(rec)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// writeWriterMaxLine leaves exactly one on-disk line at the writer's public
// maximum. The calibration write and final write both use the real writer;
// a retry handles RFC3339Nano's variable-width fractional seconds.
func writeWriterMaxLine(t *testing.T, logDir, engagementID string) string {
	t.Helper()
	path := filepath.Join(logDir, pevent.StreamFile)
	for attempt := 0; attempt < 32; attempt++ {
		if attempt > 0 {
			if err := os.Truncate(path, 0); err != nil {
				t.Fatalf("clear prior boundary attempt: %v", err)
			}
		}
		w, err := pevent.NewWriter(logDir, "reader-cap-session", "reader-cap-run")
		if err != nil {
			t.Fatalf("NewWriter: %v", err)
		}
		if _, err := w.Append(engagementID, pevent.EngagementStarted, "agent", "role", map[string]interface{}{"payload": ""}); err != nil {
			t.Fatalf("calibration Append: %v", err)
		}
		base, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read calibration line: %v", err)
		}
		if len(base) == 0 || base[len(base)-1] != '\n' {
			t.Fatalf("calibration write is not one newline-terminated line: %d bytes", len(base))
		}
		if err := os.Truncate(path, 0); err != nil {
			t.Fatalf("truncate calibration line: %v", err)
		}
		payloadBytes := pevent.MaxLineBytes - (len(base) - 1)
		if _, err := w.Append(engagementID, pevent.EngagementStarted, "agent", "role", map[string]interface{}{"payload": strings.Repeat("x", payloadBytes)}); err != nil {
			t.Fatalf("boundary Append: %v", err)
		}
		line, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read boundary line: %v", err)
		}
		if len(line) == pevent.MaxLineBytes+1 && line[len(line)-1] == '\n' {
			return path
		}
	}
	t.Fatalf("writer did not produce a line of exactly MaxLineBytes = %d", pevent.MaxLineBytes)
	return ""
}

func TestEventsReaderReadsWriterMaxLine(t *testing.T) {
	path := writeWriterMaxLine(t, t.TempDir(), "eng_reader_cap")
	lines, err := readEventLines(path, "eng_reader_cap", "", 1)
	if err != nil {
		t.Fatalf("readEventLines scanner.Err() = %v, want nil for a writer-max line", err)
	}
	if len(lines.raw) != 1 {
		t.Fatalf("readEventLines returned %d lines, want 1 for a writer-max line", len(lines.raw))
	}
}

func TestEventsIsARawPathAndSaysSo(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	if err := registry.Create(registryRoot, statusTestRow("eng_raw", registry.StateInvoking)); err != nil {
		t.Fatalf("create row: %v", err)
	}
	logDir := writeRawLog(t, root,
		rawLine("eng_raw", "tool_use_pre", "2026-08-18T10:00:01Z", "cat /etc/passwd"),
		rawLine("eng_other", "tool_use_pre", "2026-08-18T10:00:02Z", "not mine"),
		rawLine("eng_raw", "tool_use_post", "2026-08-18T10:00:03Z", "root:x:0:0"),
	)
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", logDir)

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runEvents([]string{"eng_raw"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want exitOK; stderr=%s", got, readFile(t, stderr.Name()))
	}
	out := readFile(t, stdout.Name())
	errOut := readFile(t, stderr.Name())

	if !containsAll(out, "/etc/passwd", "root:x:0:0") {
		t.Fatalf("peer events withheld raw material; it is the path that does not:\n%s", out)
	}
	if strings.Contains(out, "not mine") {
		t.Errorf("peer events leaked another engagement's lines:\n%s", out)
	}
	if !strings.Contains(errOut, "unreviewed agent and tool output") {
		t.Errorf("peer events did not warn that these lines have not crossed the status boundary; stderr=%s", errOut)
	}
	if strings.Contains(out, "RAW —") {
		t.Errorf("the warning landed on stdout, which a caller may be piping to a file:\n%s", out)
	}
	if !strings.Contains(out, "cursor:") {
		t.Errorf("no cursor in output; paging forward needs one:\n%s", out)
	}
}

func TestEventsSinceAndLimit(t *testing.T) {
	root := t.TempDir()
	logDir := writeRawLog(t, root,
		rawLine("eng_raw", "a", "2026-08-18T10:00:01Z", "first"),
		rawLine("eng_raw", "b", "2026-08-18T10:00:02Z", "second"),
		rawLine("eng_raw", "c", "2026-08-18T10:00:03Z", "third"),
	)
	t.Setenv("PEERROBOTS_LOG_DIR", logDir)

	t.Run("--since pages forward", func(t *testing.T) {
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		if got := runEvents([]string{"eng_raw", "--since", "1"}, stdout, stderr); got != exitOK {
			t.Fatalf("exit = %d, want exitOK", got)
		}
		out := readFile(t, stdout.Name())
		if strings.Contains(out, "first") {
			t.Errorf("--since 1 replayed line 1:\n%s", out)
		}
		if !containsAll(out, "second", "third") {
			t.Errorf("--since 1 dropped later lines:\n%s", out)
		}
	})

	for _, cursor := range []string{"not-a-number", "-4", ""} {
		t.Run("garbage cursor "+cursor+" still exits ok", func(t *testing.T) {
			stdout, stderr := withFakeStdio(t, t.TempDir(), "")
			args := []string{"eng_raw"}
			if cursor != "" {
				args = append(args, "--since", cursor)
			}
			if got := runEvents(args, stdout, stderr); got != exitOK {
				t.Fatalf("exit = %d, want exitOK for cursor %q; stderr=%s", got, cursor, readFile(t, stderr.Name()))
			}
			if !strings.Contains(readFile(t, stdout.Name()), "first") {
				t.Errorf("cursor %q did not degrade to the full listing", cursor)
			}
		})
	}

	t.Run("--limit keeps the newest", func(t *testing.T) {
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		if got := runEvents([]string{"eng_raw", "--limit", "1"}, stdout, stderr); got != exitOK {
			t.Fatalf("exit = %d, want exitOK", got)
		}
		out := readFile(t, stdout.Name())
		if strings.Contains(out, "first") || !strings.Contains(out, "third") {
			t.Errorf("--limit 1 kept the wrong end:\n%s", out)
		}
		if !strings.Contains(out, "last 1 of 3 events") {
			t.Errorf("--limit truncated silently; a dropped line nobody mentions is the salvage-principle-3 defect:\n%s", out)
		}
	})

	t.Run("--limit 0 exits usage", func(t *testing.T) {
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		if got := runEvents([]string{"eng_raw", "--limit", "0"}, stdout, stderr); got != exitUsage {
			t.Fatalf("exit = %d, want exitUsage", got)
		}
	})
}

func TestEventsAnchorsToRepoRootFromNestedSubdir(t *testing.T) {
	requireGitForEvents(t)
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks(root): %v", err)
	}
	runGitEvents(t, root, "init")

	sub := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", sub, err)
	}
	t.Chdir(sub)
	t.Setenv("PEERROBOTS_LOG_DIR", "")

	w, err := pevent.NewWriter("", "sess-sample0017", "run-sample0017")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	if _, err := w.Append("eng_anchor", pevent.EngagementStarted, "agent-1", "role-1", nil); err != nil {
		t.Fatalf("Append: %v", err)
	}
	wantPath := filepath.Join(root, pevent.DefaultLogDir, pevent.StreamFile)
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("test setup: writer did not write to repo root %s: %v", wantPath, err)
	}

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runEvents([]string{"eng_anchor"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want exitOK; stderr=%s", got, readFile(t, stderr.Name()))
	}
	out := readFile(t, stdout.Name())
	errOut := readFile(t, stderr.Name())
	if strings.Contains(errOut, "no event log at") {
		t.Fatalf("peer events looked in the wrong place from subdir %s: %s", sub, errOut)
	}
	if !strings.Contains(out, "eng_anchor") && !strings.Contains(out, "engagement_started") {
		t.Errorf("peer events did not find the writer's own line:\nstdout=%s\nstderr=%s", out, errOut)
	}
}

func requireGitForEvents(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
}

func runGitEvents(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"HOME="+dir,
		"XDG_CONFIG_HOME="+dir,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestEventsMissingLogIsTransactionError(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	if err := registry.Create(registryRoot, statusTestRow("eng_raw", registry.StateInvoking)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "nothing-here"))
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runEvents([]string{"eng_raw"}, stdout, stderr); got != exitTransactionError {
		t.Fatalf("exit = %d, want exitTransactionError for a missing log; stderr=%s", got, readFile(t, stderr.Name()))
	}
	if message := readFile(t, stderr.Name()); !strings.Contains(message, "event log unavailable") || strings.Contains(message, "no engagement") {
		t.Fatalf("known-row control did not reach the missing-log path: %s", message)
	}
}

func TestEventsUsageAndArgErrors(t *testing.T) {
	t.Setenv("PEERROBOTS_LOG_DIR", t.TempDir())
	for _, tc := range []struct {
		name string
		args []string
		want int
	}{
		{"no id", nil, exitUsage},
		{"two ids", []string{"a", "b"}, exitUsage},
		{"unknown flag", []string{"a", "--bogus"}, exitUsage},
		{"--since without value", []string{"a", "--since"}, exitUsage},
		{"--help", []string{"--help"}, exitOK},
		{"-h", []string{"-h"}, exitOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr := withFakeStdio(t, t.TempDir(), "")
			if got := runEvents(tc.args, stdout, stderr); got != tc.want {
				t.Fatalf("exit = %d, want %d; stderr=%s", got, tc.want, readFile(t, stderr.Name()))
			}
		})
	}
}

func TestEventsScanFailuresRejectPartialOutput(t *testing.T) {
	for _, shape := range []string{"readable", "directory", "oversized-after-valid"} {
		t.Run(shape, func(t *testing.T) {
			root := t.TempDir()
			regRoot := filepath.Join(root, "registry")
			if err := registry.Create(regRoot, statusTestRow("eng_scan", registry.StateInvoking)); err != nil {
				t.Fatal(err)
			}
			logDir := filepath.Join(root, "events")
			if err := os.MkdirAll(logDir, 0755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(logDir, pevent.StreamFile)
			good := rawLine("eng_scan", "start", "2026-10-14T00:00:00Z", "positive control") + "\n"
			switch shape {
			case "readable":
				if err := os.WriteFile(path, []byte(good), 0644); err != nil {
					t.Fatal(err)
				}
			case "directory":
				if err := os.Mkdir(path, 0755); err != nil {
					t.Fatal(err)
				}
			case "oversized-after-valid":
				if err := os.WriteFile(path, []byte(good+strings.Repeat("x", 2*1024*1024)+"\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PEER_REGISTRY_ROOT", regRoot)
			t.Setenv("PEERROBOTS_LOG_DIR", logDir)
			for _, jsonFlag := range []bool{false, true} {
				out, errout := withFakeStdio(t, t.TempDir(), "")
				args := []string{"eng_scan"}
				if jsonFlag {
					args = append(args, "--json")
				}
				got := runEvents(args, out, errout)
				body := readFile(t, out.Name())
				if shape == "readable" {
					if got != exitOK || !strings.Contains(body, "positive control") {
						t.Fatalf("positive control exit=%d body=%q stderr=%s", got, body, readFile(t, errout.Name()))
					}
				} else {
					if got != exitTransactionError || (!jsonFlag && body != "") || strings.Contains(body, "positive control") || !strings.Contains(readFile(t, errout.Name()), "event log unreadable") {
						t.Fatalf("scan failure exit=%d body=%q stderr=%s", got, body, readFile(t, errout.Name()))
					}
					if jsonFlag {
						var problem askCLIError
						if err := json.Unmarshal([]byte(body), &problem); err != nil || problem.Kind != "cli_error" {
							t.Fatalf("scan failure JSON=%q err=%v", body, err)
						}
					}
				}
			}
		})
	}
}
