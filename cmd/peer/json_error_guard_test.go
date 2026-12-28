package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestJSONVerbsAlwaysWriteOneObjectOnFailure(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"result latest on empty state", []string{"result", "--latest", "--json"}, "no engagement has a captured result yet"},
		{"result with no id", []string{"result", "--json"}, "missing engagement id"},
		{"result unknown id", []string{"result", "--json", "eng_nope"}, "eng_nope"},
		{"status unknown id", []string{"status", "eng_nope", "--json"}, "no engagement eng_nope"},
		{"nudge unknown id", []string{"nudge", "--json", "eng_nope", "--", "hello"}, "eng_nope"},
		{"doctor bad flag", []string{"doctor", "--json", "--no-such-flag"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PEERROBOTS_DIR", t.TempDir())
			dir := t.TempDir()
			o, e := withFakeStdio(t, dir, "")
			code := run(tc.args, o, e)
			o.Close()
			e.Close()
			stdout := readFile(t, filepath.Join(dir, "stdout"))
			if code == exitOK {
				t.Skipf("verb succeeded here (stdout %q); nothing to guard", stdout)
			}
			dec := json.NewDecoder(strings.NewReader(stdout))
			var obj map[string]interface{}
			if err := dec.Decode(&obj); err != nil {
				t.Fatalf("exit %d left no JSON object on stdout: %v\nstdout=%q\nstderr=%q", code, err, stdout, readFile(t, filepath.Join(dir, "stderr")))
			}
			if dec.More() {
				t.Fatalf("exit %d wrote more than one object: %q", code, stdout)
			}
			if obj["kind"] == "cli_error" {
				msg, _ := obj["error"].(map[string]interface{})["message"].(string)
				if strings.TrimSpace(msg) == "" || !strings.Contains(msg, tc.want) {
					t.Fatalf("cli_error message %q does not carry %q", msg, tc.want)
				}
			}
		})
	}
}

func TestGuardLeavesNonJSONFailuresAlone(t *testing.T) {
	t.Setenv("PEERROBOTS_DIR", t.TempDir())
	dir := t.TempDir()
	o, e := withFakeStdio(t, dir, "")
	code := run([]string{"result", "--latest"}, o, e)
	o.Close()
	e.Close()
	if code == exitOK {
		t.Fatal("result --latest on empty state should fail")
	}
	if got := readFile(t, filepath.Join(dir, "stdout")); got != "" {
		t.Fatalf("a non-JSON failure must not gain a JSON object: %q", got)
	}
}
