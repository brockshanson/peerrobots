package main

import (
	"reflect"
	"testing"
)

func TestExtractBaseRefFlag(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantRef  string
		wantRest []string
		wantErr  bool
	}{
		{
			name:     "absent leaves args untouched",
			args:     []string{"codex", "do the thing"},
			wantRef:  "",
			wantRest: []string{"codex", "do the thing"},
		},
		{
			name:     "space form",
			args:     []string{"--base-ref", "abc1234", "codex", "do the thing"},
			wantRef:  "abc1234",
			wantRest: []string{"codex", "do the thing"},
		},
		{
			name:     "equals form",
			args:     []string{"--base-ref=abc1234", "codex", "do the thing"},
			wantRef:  "abc1234",
			wantRest: []string{"codex", "do the thing"},
		},
		{
			name:     "flag after positionals still parses",
			args:     []string{"codex", "do the thing", "--base-ref", "origin/example-branch"},
			wantRef:  "origin/example-branch",
			wantRest: []string{"codex", "do the thing"},
		},
		{
			name:     "coexists with the other hire flags",
			args:     []string{"--voices", "3", "--base-ref=HEAD~5", "codex", "brief", "--parent", "sample0014"},
			wantRef:  "HEAD~5",
			wantRest: []string{"--voices", "3", "codex", "brief", "--parent", "sample0014"},
		},
		{
			name:     "a ref containing an equals sign survives the equals form",
			args:     []string{"--base-ref=refs/heads/feat=x", "codex", "brief"},
			wantRef:  "refs/heads/feat=x",
			wantRest: []string{"codex", "brief"},
		},
		{
			name:    "space form with no value",
			args:    []string{"codex", "brief", "--base-ref"},
			wantErr: true,
		},
		{
			name:    "space form must not swallow a following flag",
			args:    []string{"--base-ref", "--voices", "3", "codex", "brief"},
			wantErr: true,
		},
		{
			name:    "equals form with empty value",
			args:    []string{"--base-ref=", "codex", "brief"},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotRef, gotRest, err := extractBaseRefFlag(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got ref=%q rest=%v", gotRef, gotRest)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotRef != tc.wantRef {
				t.Errorf("ref: got %q, want %q", gotRef, tc.wantRef)
			}
			if !reflect.DeepEqual(gotRest, tc.wantRest) {
				t.Errorf("rest: got %v, want %v", gotRest, tc.wantRest)
			}
		})
	}
}

func TestExtractBaseRefFlagIsIndependentOfModelFlag(t *testing.T) {
	args := []string{"--model", "gpt-5.6-luna", "--base-ref", "abc1234", "codex", "brief"}

	model, rest, err := extractModelFlag(args)
	if err != nil {
		t.Fatalf("extractModelFlag: %v", err)
	}
	baseRef, rest, err := extractBaseRefFlag(rest)
	if err != nil {
		t.Fatalf("extractBaseRefFlag: %v", err)
	}

	if model != "gpt-5.6-luna" {
		t.Errorf("model: got %q, want %q", model, "gpt-5.6-luna")
	}
	if baseRef != "abc1234" {
		t.Errorf("baseRef: got %q, want %q", baseRef, "abc1234")
	}
	if want := []string{"codex", "brief"}; !reflect.DeepEqual(rest, want) {
		t.Errorf("rest: got %v, want %v", rest, want)
	}
}
