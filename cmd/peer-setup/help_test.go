package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/setup"
)

func TestSetupHelpGolden(t *testing.T) {
	selected := ""
	for i, arg := range os.Args {
		if strings.HasPrefix(arg, "-test.run=") {
			selected = strings.TrimPrefix(arg, "-test.run=")
		} else if arg == "-test.run" && i+1 < len(os.Args) {
			selected = os.Args[i+1]
		}
	}
	for _, verb := range []string{"guide", "detect", "plan", "apply", "verify", "journey", "uninstall", "version", "help"} {
		t.Run(verb, func(t *testing.T) {
			oldEnv := newEnv
			newEnv = func() setup.Env { t.Fatal("help attempted machine detection"); return setup.Env{} }
			t.Cleanup(func() { newEnv = oldEnv })
			code, got, errOut := capture(t, "help", verb)
			if code != exitOK || errOut != "" {
				t.Fatalf("help %s = %d, stderr %q", verb, code, errOut)
			}
			for _, args := range [][]string{{verb, "--help"}, {verb, "-h"}} {
				code, out, errOut := capture(t, args...)
				if code != exitOK || out != got || errOut != "" {
					t.Fatalf("%v differs from help %s: code %d, stdout %q, stderr %q", args, verb, code, out, errOut)
				}
			}
			path := filepath.Join("testdata", "help-"+verb+".golden")
			if os.Getenv("UPDATE_GOLDEN") == "1" {
				if selected != "^TestSetupHelpGolden$/^"+verb+"$" {
					t.Fatal("UPDATE_GOLDEN requires the exact anchored test and verb selection")
				}
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(got), 0644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Fatalf("help %s differs from %s:\n%s", verb, path, got)
			}
		})
	}
}

func TestSetupUnknownVerbIsOneLine(t *testing.T) {
	for _, tc := range []struct{ verb, suggestion string }{{"detec", "detect"}, {"VERFIY", "verify"}, {"un", "uninstall"}, {"frobnicate", ""}} {
		for _, args := range [][]string{{tc.verb}, {"help", tc.verb}, {tc.verb, "--help"}} {
			code, out, errOut := capture(t, args...)
			if code != exitUsage || out != "" || strings.Count(errOut, "\n") != 1 || !strings.Contains(errOut, "unknown verb") {
				t.Fatalf("%v = %d, %q, %q", args, code, out, errOut)
			}
			if tc.suggestion != "" && !strings.Contains(errOut, "did you mean \""+tc.suggestion+"\"?") {
				t.Errorf("%v omitted suggestion %q: %s", args, tc.suggestion, errOut)
			}
			if tc.suggestion == "" && strings.Contains(errOut, "did you mean") {
				t.Errorf("distant typo got suggestion: %s", errOut)
			}
		}
	}
}

func TestSetupVersionAlias(t *testing.T) {
	for _, flags := range [][]string{nil, {"--json"}, {"--help"}, {"-h"}, {"--json", "--help"}, {"--json", "-h"}} {
		code, want, errOut := capture(t, append([]string{"version"}, flags...)...)
		if code != exitOK || errOut != "" {
			t.Fatalf("version = %d: %s", code, errOut)
		}
		code, got, errOut := capture(t, append([]string{"--version"}, flags...)...)
		if code != exitOK || got != want || errOut != "" {
			t.Fatalf("alias = %d, %q, %q; want %q", code, got, errOut, want)
		}
	}
}

func TestSetupHelpValuesRemainData(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{{"apply", "--plan", "--help"}, {"plan", "--preset", "--help"}} {
		code, out, errOut := capture(t, args...)
		if code == exitOK || strings.Contains(out, "usage:") || !strings.Contains(errOut, "--help") {
			t.Fatalf("%v was treated as help: %d, %q, %q", args, code, out, errOut)
		}
	}
	code, out, errOut := capture(t, "apply", "--plan", "absent-plan.json", "--help")
	if code != exitOK || !strings.HasPrefix(out, "usage: peer-setup apply ") || errOut != "" {
		t.Fatalf("help after flags = %d, %q, %q", code, out, errOut)
	}
}
