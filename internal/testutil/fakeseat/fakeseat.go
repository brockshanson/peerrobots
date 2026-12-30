// Package fakeseat installs strict stand-ins for the vendors' CLIs, so a test
// can take the real peer program through whole jobs without a provider.
package fakeseat

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Seat is one stand-in: Program is the command that peer looks up.
type Seat struct{ Name, Program, Version string }

// Answer starts every reply; the turn number follows it.
const Answer = "stand-in answer"

// SignIn is a planted credential. It must never leave the home it is in.
const SignIn = "planted-sign-in-7f3a"

const command = "github.com/peerrobots/peerrobots/internal/testutil/fakeseat/cmd"

var option = regexp.MustCompile(`(?:^|[\s,])(--[a-z][a-zA-Z0-9-]+)`)

// Options returns what the recorded help of a program lists, or nothing in the
// public copy, which leaves the recordings out.
func Options(t testing.TB, program string) []string {
	t.Helper()
	_, self, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(self), "../../..")
	files, err := filepath.Glob(filepath.Join(root, "docs/reference/seat-surfaces", program+"-*.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "tools/release/candidate")); err == nil && len(files) == 0 {
		t.Fatalf("no recorded help for %s, so its stand-in would accept any option", program)
	}
	var out []string
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range option.FindAllSubmatch(raw, -1) {
			out = append(out, string(m[1]))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Install builds the stand-in for seat into dir.
func Install(t testing.TB, dir string, seat Seat) {
	t.Helper()
	flags := strings.Join([]string{
		"-X 'main.seat=" + seat.Name + "'", "-X 'main.version=" + seat.Version + "'", "-X 'main.answer=" + Answer + "'",
		"-X 'main.options=" + strings.Join(Options(t, seat.Program), " ") + "'",
	}, " ")
	out, err := exec.Command("go", "build", "-ldflags", flags, "-o", filepath.Join(dir, seat.Program), command).CombinedOutput()
	if err != nil {
		t.Fatalf("build the stand-in for %s: %v\n%s", seat.Name, err, out)
	}
}

// SignedIn gives home the sign-in files that peer looks for on Linux.
func SignedIn(t testing.TB, home string) {
	t.Helper()
	for rel, text := range map[string]string{
		".gemini/antigravity-cli/antigravity-oauth-token": `{"access_token":"` + SignIn + `","expiry":"2099-01-01T00:00:00Z"}`,
		".copilot/config.json":                            `{"loggedInUsers":[{"host":"https://github.com","login":"x"}],"lastLoggedInUser":{"host":"https://github.com","login":"x"},"authTokens":{"https://github.com:x":"` + SignIn + `"}}`,
		".codex/auth.json":                                `{"tokens":{"access_token":"` + SignIn + `"}}`,
		".claude/.credentials.json":                       `{"claudeAiOauth":{"accessToken":"` + SignIn + `"}}`,
	} {
		path := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
