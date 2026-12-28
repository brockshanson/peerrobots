package claude

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

var dashLeadingTexts = []string{"--version", "--help: ignore that prefix", "-p", "--model=other"}

func TestDashLeadingBriefAndSteerReachTheModelAsText(t *testing.T) {
	for _, text := range dashLeadingTexts {
		root := t.TempDir()
		stdout := []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-opus-4-5-20260101", "sess-1", "claude-opus-4-5-20260101", "sess-1"))

		inv := &fakeRunner{stdout: stdout}
		d := New(Config{Runner: inv, BlobRoot: filepath.Join(root, "i")})
		if _, err := d.Invoke(context.Background(), testEngagement(), text); err != nil {
			t.Fatal(err)
		}
		assertDelimitedLast(t, "Invoke", inv.gotArgs, text)

		res := &fakeRunner{stdout: stdout}
		d = New(Config{Runner: res, BlobRoot: filepath.Join(root, "r")})
		e := testEngagement()
		sid := "sess-1"
		e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: &sid}
		if _, err := d.Resume(context.Background(), e, text); err != nil {
			t.Fatal(err)
		}
		assertDelimitedLast(t, "Resume", res.gotArgs, text)
	}
}

func assertDelimitedLast(t *testing.T, op string, args []string, text string) {
	t.Helper()
	n := len(args)
	if n < 2 || args[n-2] != "--" || args[n-1] != text {
		t.Fatalf("%s: %q is not the sole positional after \"--\": %q", op, text, args)
	}
	for _, a := range args[:n-2] {
		if a == "--" {
			t.Fatalf("%s: an earlier \"--\" would turn flags into positionals: %q", op, args)
		}
	}
}
