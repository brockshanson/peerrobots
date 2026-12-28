package main

import (
	"reflect"
	"testing"
)

func TestExtractModelFlag(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		wantModel string
		wantRest  []string
		wantErr   bool
	}{
		{
			name:      "no flag",
			args:      []string{"codex", "hello"},
			wantModel: "",
			wantRest:  []string{"codex", "hello"},
		},
		{
			name:      "space form",
			args:      []string{"--model", "gpt-5.6-sol", "codex", "hello"},
			wantModel: "gpt-5.6-sol",
			wantRest:  []string{"codex", "hello"},
		},
		{
			name:      "equals form",
			args:      []string{"--model=gpt-5.6-sol", "codex", "hello"},
			wantModel: "gpt-5.6-sol",
			wantRest:  []string{"codex", "hello"},
		},
		{
			name:      "flag after positionals still parses",
			args:      []string{"codex", "hello", "--model", "gpt-5.6-sol"},
			wantModel: "gpt-5.6-sol",
			wantRest:  []string{"codex", "hello"},
		},
		{
			name:      "equals form interleaved with other flags",
			args:      []string{"--voices", "2", "--model=gpt-5.6-luna", "codex", "hello"},
			wantModel: "gpt-5.6-luna",
			wantRest:  []string{"--voices", "2", "codex", "hello"},
		},
		{
			name:    "space form missing value errors",
			args:    []string{"--model"},
			wantErr: true,
		},
		{
			name:    "space form flag-shaped value errors",
			args:    []string{"--model", "--voices", "2", "codex", "hello"},
			wantErr: true,
		},
		{
			name:    "equals form empty value errors",
			args:    []string{"--model="},
			wantErr: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			model, rest, err := extractModelFlag(c.args)
			if c.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if model != c.wantModel {
				t.Errorf("model = %q, want %q", model, c.wantModel)
			}
			if !reflect.DeepEqual(rest, c.wantRest) {
				t.Errorf("rest = %#v, want %#v", rest, c.wantRest)
			}
		})
	}
}
