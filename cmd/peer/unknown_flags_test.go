package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/ledger"
)

type unknownFlagTestLauncher struct {
	detachTestLauncher
	calls int
}

func (l *unknownFlagTestLauncher) Invoke(context.Context, *driver.Engagement, string) (*envelope.Envelope, error) {
	l.calls++
	return nil, errors.New("offline unexpected provider call")
}
func TestUnknownFlagsAskAndHireAreNamedBeforeEffects(t *testing.T) {
	for _, verb := range []string{"ask", "hire"} {
		t.Run(verb, func(t *testing.T) {
			for _, position := range []string{"before", "after", "brief", "short", "equals"} {
				t.Run(position, func(t *testing.T) {
					_, out, errout, root := briefHarness(t, verb == "hire", "")
					l := &unknownFlagTestLauncher{}
					resolve := func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
						return l, "fixture", "", nil
					}
					resolveAskLauncher = resolve
					resolveHireLauncher = resolve
					flag := "--bgoos"
					args := []string{flag, "codex", "brief"}
					switch position {
					case "after":
						args = []string{"codex", "brief", flag}
					case "brief":
						args = []string{"codex", flag}
					case "short":
						flag = "-b"
						args = []string{"codex", "brief", flag}
					case "equals":
						flag = "--modle=--json"
						args = []string{"codex", "brief", flag}
					}
					handler := runAsk
					if verb == "hire" {
						handler = runHire
					}
					code := handler(args, out, errout)
					msg := readFile(t, errout.Name())
					if code != exitUsage || !strings.Contains(msg, "unknown flag "+flag) || readFile(t, out.Name()) != "" {
						t.Fatalf("unknown flag not named: args=%q exit=%d out=%q err=%s", args, code, readFile(t, out.Name()), msg)
					}
					if l.calls != 0 {
						t.Fatalf("provider called %d", l.calls)
					}
					entries, err := os.ReadDir(root)
					if err != nil {
						t.Fatal(err)
					}
					if len(entries) != 0 {
						t.Fatalf("usage created state: %v", entries)
					}
				})
			}
		})
	}
}
func TestUnknownFlagsAskJSONKeepsFormatOwnership(t *testing.T) {
	for _, args := range [][]string{{"--bgoos", "codex", "brief", "--json"}, {"--json", "codex", "brief", "--bgoos"}} {
		l, out, errout, root := askJSONHarness(t, "success")
		code := runAsk(args, out, errout)
		got := oneAskJSONObject(t, readFile(t, out.Name()))
		detail := got["error"].(map[string]interface{})
		if code != exitUsage || got["kind"] != "cli_error" || detail["code"] != "usage_error" || !strings.Contains(detail["message"].(string), "unknown flag --bgoos") {
			t.Fatalf("JSON ownership lost: code=%d got=%#v", code, got)
		}
		if l.calls != 0 {
			t.Fatalf("provider called")
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("created state: %v", entries)
		}
	}
}
func TestUnknownFlagsLedgerNamedBeforeQuery(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "pricebook.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	old := readLedgerMeter
	t.Cleanup(func() { readLedgerMeter = old })
	calls := 0
	readLedgerMeter = func(context.Context) (ledger.Meter, error) { calls++; return nil, errors.New("offline") }
	for _, args := range [][]string{{"--bgoos", "seats", "--dir", root}, {"seats", "--bgoos", "--dir", root}, {"seats", "--dir", root, "--bgoos", "--json"}, {"bead", "--bgoos", "--dir", root}, {"bead", "PeerRobots-test", "--bgoos", "--dir", root}} {
		code, out, stderr := ledgerJSONRun(t, args...)
		if code != exitUsage || out != "" || !strings.Contains(stderr, "unknown flag --bgoos") {
			t.Fatalf("unknown reached query or arity error: args=%q exit=%d out=%q stderr=%s", args, code, out, stderr)
		}
	}
	if calls != 0 {
		t.Fatalf("meter called %d", calls)
	}
}
func TestUnknownFlagsKnownLaunchControlsPreserveCallerBytes(t *testing.T) {
	for _, verb := range []string{"ask", "hire"} {
		t.Run(verb, func(t *testing.T) {
			for _, source := range []string{"delimiter", "file", "model-equals"} {
				t.Run(source, func(t *testing.T) {
					caller := "--bgoos ' \" `literal`\n$(literal)\n"
					l, out, errout, _ := briefHarness(t, verb == "hire", caller)
					args := []string{"--model", "fixture", "codex", "--", caller}
					switch source {
					case "file":
						path := filepath.Join(t.TempDir(), "--json")
						if err := os.WriteFile(path, []byte(caller), 0600); err != nil {
							t.Fatal(err)
						}
						args = []string{"codex", "--brief-file", path, "--model=fixture"}
					case "model-equals":
						caller = "ordinary brief"
						l.caller = caller
						args = []string{"codex", caller, "--model=--bgoos"}
					}
					if verb == "hire" && source != "delimiter" {
						args = append(args, "--base-ref", "HEAD", "--voices", "1")
					}
					handler := runAsk
					if verb == "hire" {
						handler = runHire
					}
					code := handler(args, out, errout)
					if code != exitProviderFailed || l.calls != 1 {
						t.Fatalf("known controls rejected: args=%q exit=%d calls=%d stderr=%s", args, code, l.calls, readFile(t, errout.Name()))
					}
				})
			}
		})
	}
}
func TestUnknownFlagsKnownLedgerControlsAndDelimiter(t *testing.T) {
	root := ledgerJSONFixture(t)
	old := readLedgerMeter
	t.Cleanup(func() { readLedgerMeter = old })
	readLedgerMeter = func(context.Context) (ledger.Meter, error) { t.Fatal("JSON invoked meter"); return nil, nil }
	for _, args := range [][]string{{"--json", "seats", "--dir", root}, {"seats", "--dir=" + root, "--json"}, {"bead", "--dir", root, "--json", "--", "PeerRobots-target"}} {
		code, out, stderr := ledgerJSONRun(t, args...)
		if code != exitOK || !strings.HasPrefix(out, "[") {
			t.Fatalf("known ledger options rejected: args=%q exit=%d out=%q stderr=%s", args, code, out, stderr)
		}
	}
	ledgerCLIEnvelope(t, root, "eng_dash_bead", "codex", envelope.UnreportedUsage(), "--bgoos")
	code, out, stderr := ledgerJSONRun(t, "bead", "--dir", root, "--json", "--", "--bgoos")
	if code != exitOK || !strings.Contains(out, `"turns":1`) {
		t.Fatalf("delimiter bead rejected: exit=%d out=%q stderr=%s", code, out, stderr)
	}
}
func TestUnknownFlagsMissingValuesDoNotRebind(t *testing.T) {
	for _, verb := range []string{"ask", "hire"} {
		t.Run(verb, func(t *testing.T) {
			_, out, errout, root := briefHarness(t, verb == "hire", "")
			l := &unknownFlagTestLauncher{}
			resolve := func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
				return l, "fixture", "", nil
			}
			resolveAskLauncher = resolve
			resolveHireLauncher = resolve
			args := []string{"codex", "brief", "--model", "--bgoos"}
			handler := runAsk
			if verb == "hire" {
				handler = runHire
			}
			code := handler(args, out, errout)
			if code != exitUsage || !strings.Contains(readFile(t, errout.Name()), "--model requires a nonempty value") || l.calls != 0 {
				t.Fatalf("bad missing-value ownership: code=%d calls=%d stderr=%s", code, l.calls, readFile(t, errout.Name()))
			}
			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("created state: %v", entries)
			}
		})
	}
}
func TestUnknownFlagsPureValueOwnership(t *testing.T) {
	for _, tc := range []struct {
		verb string
		args []string
	}{{"ask", []string{"codex", "brief", "--model=--json"}}, {"hire", []string{"codex", "brief", "--base-ref=--bgoos"}}, {"ledger", []string{"seats", "--dir=--json"}}, {"ask", []string{"codex", "--brief-file", "./--json"}}} {
		jsonOut, rest, err := classifyCLITokens(tc.args, tc.verb)
		if err != nil || jsonOut || fmt.Sprint(rest) != fmt.Sprint(tc.args) {
			t.Fatalf("value reclassified: verb=%s args=%q rest=%q json=%v err=%v", tc.verb, tc.args, rest, jsonOut, err)
		}
	}
}
