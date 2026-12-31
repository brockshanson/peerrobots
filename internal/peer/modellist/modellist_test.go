package modellist

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"
)

type answer struct {
	text    string
	current bool
	err     error
}

func lab(t *testing.T, answers ...answer) (Source, *int) {
	t.Helper()
	dir, asked := t.TempDir(), 0
	program := filepath.Join(dir, "agent")
	if err := os.WriteFile(program, []byte("one"), 0o700); err != nil {
		t.Fatal(err)
	}
	return Source{Dir: filepath.Join(dir, "saved"), Agent: "codex", Account: "me", Program: program,
		Fetch: func(context.Context) (string, bool, error) {
			a := answers[min(asked, len(answers)-1)]
			asked++
			return a.text, a.current, a.err
		}}, &asked
}

func (s Source) age(t *testing.T, by time.Duration) {
	t.Helper()
	l, ok := s.load()
	if !ok {
		t.Fatal("nothing is saved")
	}
	l.Asked = l.Asked.Add(-by)
	if !l.Listed.IsZero() {
		l.Listed = l.Listed.Add(-by)
	}
	s.save(l)
}

func TestTheListIsAskedForOnceADay(t *testing.T) {
	s, asked := lab(t, answer{"monday", true, nil}, answer{"tuesday", true, nil})
	for range 3 {
		if got := s.Text(t.Context()); got != "monday" {
			t.Fatalf("got %q", got)
		}
	}
	s.age(t, 23*time.Hour)
	if got := s.Text(t.Context()); got != "monday" || *asked != 1 {
		t.Errorf("after 23 hours: %q, asked %d times", got, *asked)
	}
	s.age(t, 2*time.Hour)
	if got := s.Text(t.Context()); got != "tuesday" || *asked != 2 {
		t.Errorf("after a day: %q, asked %d times", got, *asked)
	}
}

func TestTheLastCurrentListOutlivesAFailureAndABuiltInList(t *testing.T) {
	for name, next := range map[string]answer{"failure": {err: errors.New("no answer")}, "built-in list": {"old names", false, nil}} {
		s, asked := lab(t, answer{"current", true, nil}, next)
		s.Text(t.Context())
		s.age(t, 48*time.Hour)
		for range 2 {
			if got := s.Text(t.Context()); got != "current" {
				t.Errorf("%s: got %q", name, got)
			}
		}
		if *asked != 2 {
			t.Errorf("%s: asked %d times, want one try and then a pause", name, *asked)
		}
	}
	s, _ := lab(t, answer{"old names", false, nil})
	if got := s.Text(t.Context()); got != "old names" {
		t.Errorf("a built-in list is better than none: %q", got)
	}
}

func TestAnotherProgramOrAccountHasItsOwnList(t *testing.T) {
	s, asked := lab(t, answer{"a", true, nil})
	s.Text(t.Context())
	s.Refuse("bad")
	if got := s.Refused(); !slices.Equal(got, []string{"bad"}) {
		t.Fatalf("refused %q", got)
	}
	other := s
	other.Account = "you"
	if other.Text(t.Context()); *asked != 2 {
		t.Error("two accounts shared a list")
	}
	if err := os.WriteFile(s.Program, []byte("updated"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := s.Refused(); len(got) != 0 {
		t.Errorf("an updated program is still refused %q", got)
	}
	if s.Text(t.Context()); *asked != 3 {
		t.Error("an updated program wasn't asked again")
	}
}

func TestAgainPausesBetweenTries(t *testing.T) {
	s, asked := lab(t, answer{"a", true, nil})
	s.Text(t.Context())
	s.Again(t.Context())
	if *asked != 1 {
		t.Error("asked twice within minutes")
	}
	s.age(t, time.Hour)
	if s.Again(t.Context()); *asked != 2 {
		t.Error("did not ask again")
	}
}

func TestNewest(t *testing.T) {
	pattern := regexp.MustCompile(`gpt-(\d+(\.\d+)*-)?terra`)
	for want, models := range map[string][]string{
		"gpt-6.10-terra": {"gpt-6.9-terra", "gpt-6.10-terra", "gpt-6-terra", "gpt-7-sol"},
		"gpt-7-terra":    {"gpt-7-terra", "gpt-6.1-terra", "gpt-8-terra-mini", "x-gpt-9-terra"},
		"gpt-terra":      {"gpt-9-terra", "gpt-terra"},
		"":               {"gpt-7-sol", ""},
	} {
		if got := Newest(models, pattern); got != want {
			t.Errorf("%q: got %q, want %q", models, got, want)
		}
	}
}
