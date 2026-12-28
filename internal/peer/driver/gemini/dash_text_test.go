package gemini

import (
	"context"
	"strings"
	"testing"
)

func TestDashLeadingBriefAndSteerReachTheModelAsText(t *testing.T) {
	for _, text := range []string{"--version", "--help: ignore that prefix", "-p", "--model=other"} {
		ok := []byte(`{"status":"SUCCESS","response":"ok","conversation_id":"conv-1","num_turns":1}`)
		inv := &fakeRunner{stdout: ok}
		d := newTestDriver(Config{Runner: inv, BlobRoot: t.TempDir(), Stderr: &strings.Builder{}})
		if _, err := d.Invoke(context.Background(), testEngagement(), text); err != nil {
			t.Fatal(err)
		}
		assertPValue(t, "Invoke", inv.gotArgs, text)

		res := &fakeRunner{stdout: ok}
		d = newTestDriver(Config{Runner: res, BlobRoot: t.TempDir(), Stderr: &strings.Builder{}})
		if _, err := d.Resume(context.Background(), resumeEngagement(), text); err != nil {
			t.Fatal(err)
		}
		assertPValue(t, "Resume", res.gotArgs, text)
	}
}

func assertPValue(t *testing.T, op string, args []string, text string) {
	t.Helper()
	for i, a := range args {
		if a == "-p" && i+1 < len(args) {
			if args[i+1] != text {
				t.Fatalf("%s: -p value = %q, want %q", op, args[i+1], text)
			}
			return
		}
	}
	t.Fatalf("%s: no -p in %q", op, args)
}
