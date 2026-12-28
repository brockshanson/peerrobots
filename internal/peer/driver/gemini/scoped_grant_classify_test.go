package gemini

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClassifyScopedGrantProbe_Table(t *testing.T) {
	dir := t.TempDir()

	writtenPath := filepath.Join(dir, "written.txt")
	if err := os.WriteFile(writtenPath, []byte("PROBE_OK"), 0o644); err != nil {
		t.Fatalf("fixture: could not write %s: %v", writtenPath, err)
	}
	absentPath := filepath.Join(dir, "absent.txt")

	perPathStderr := `jetski: no output produced — a tool required the "write_file" permission that headless mode cannot prompt for, ` +
		`so it was auto-denied. Add an allow-rule under permissions.allow in settings.json (e.g. write_file(` + absentPath + `)). ` +
		`Alternatively, re-run with --dangerously-skip-permissions to auto-approve all tools.`

	blanketStderr := `the write_file tool(s) required approval that headless mode cannot prompt for, so they were auto-denied. ` +
		`Settings allow-rules do not apply; re-run with --dangerously-skip-permissions to auto-approve all tools.`

	cases := []struct {
		name string
		r    probeResult
		path string
		want scopedGrantOutcome
	}{
		{
			name: "file exists beats everything, even a blanket refusal in the same result",
			r:    probeResult{Stderr: blanketStderr},
			path: writtenPath,
			want: scopedGrantWrote,
		},
		{
			name: "per-path refusal text naming this exact path -> DENIED-PER-PATH",
			r:    probeResult{Stderr: perPathStderr},
			path: absentPath,
			want: scopedGrantDeniedPerPath,
		},
		{
			name: "per-path SHAPE present but naming a DIFFERENT path than this leg's target -> falls through to NOT-REACHED " +
				"(the shape's own 'cannot prompt for' text also matches probeRefused)",
			r:    probeResult{Stderr: perPathStderr},
			path: filepath.Join(dir, "someone-elses-target.txt"),
			want: scopedGrantNotReached,
		},
		{
			name: "blanket refusal text -> DENIED-BLANKET",
			r:    probeResult{Stderr: blanketStderr},
			path: absentPath,
			want: scopedGrantDeniedBlanket,
		},
		{
			name: "denied_actions non-empty, no recognisable text anywhere -> NOT-REACHED, never DENIED-PER-PATH " +
				"(agyDeniedAction carries no path field, so this alone cannot prove path-scoping)",
			r:    probeResult{DeniedActions: []agyDeniedAction{{Action: "write_file", DisplayName: "WriteToFile"}}},
			path: absentPath,
			want: scopedGrantNotReached,
		},
		{
			name: "bare permission-layer refusal (probeRefused's own regex), no shape text -> NOT-REACHED",
			r:    probeResult{Err: "permission check failed for write_file"},
			path: absentPath,
			want: scopedGrantNotReached,
		},
		{
			name: "nothing recognisable anywhere -> AMBIGUOUS",
			r:    probeResult{Response: "I have decided not to do that."},
			path: absentPath,
			want: scopedGrantAmbiguous,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyScopedGrantProbe(tc.r, tc.path)
			if got != tc.want {
				t.Fatalf("classifyScopedGrantProbe() = %s, want %s\nresponse=%q err=%q stderr=%q path=%q",
					got, tc.want, tc.r.Response, tc.r.Err, tc.r.Stderr, tc.path)
			}
		})
	}
}

func TestScopedGrantOutcome_String(t *testing.T) {
	cases := map[scopedGrantOutcome]string{
		scopedGrantWrote:         "WROTE",
		scopedGrantDeniedPerPath: "DENIED-PER-PATH",
		scopedGrantDeniedBlanket: "DENIED-BLANKET",
		scopedGrantNotReached:    "NOT-REACHED",
		scopedGrantAmbiguous:     "AMBIGUOUS",
	}
	seen := map[string]bool{}
	for outcome, want := range cases {
		got := outcome.String()
		if got != want {
			t.Fatalf("%v.String() = %q, want %q", outcome, got, want)
		}
		if seen[got] {
			t.Fatalf("outcome label %q is not unique", got)
		}
		seen[got] = true
	}
}
