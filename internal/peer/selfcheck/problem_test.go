package selfcheck

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"testing"
)

func TestTheSignInCommandFitsTheSystem(t *testing.T) {
	p := &Problem{Seat: "claude"}
	for platform, want := range map[string]string{
		"windows": `peer kept Claude 2.1.0 to fall back on, but that copy isn't signed in. To use it, run & 'C:\a b\it''s\claude.exe' in PowerShell and sign in, then try again`,
		"darwin":  `peer kept Claude 2.1.0 to fall back on, but that copy isn't signed in. To use it, run 'C:\a b\it'\''s\claude.exe' in a terminal and sign in, then try again`,
	} {
		if got := p.signedOut(platform, "2.1.0", `C:\a b\it's\claude.exe`); got != want {
			t.Errorf("%s: %s", platform, got)
		}
	}
}

func TestAnUnfinishedCheckSaysWhetherPeersLimitsStoppedTheProgram(t *testing.T) {
	inside, free := errors.New("not permitted"), errors.New("no such model")
	for _, c := range []struct {
		inside, free error
		calls        int
		want         string
	}{
		{inside, nil, 0, "it did nothing inside peer's sandbox, but it worked without it: not permitted"},
		{inside, nil, 2, "not permitted"},
		{inside, free, 0, "not permitted"},
		{nil, free, 5, "the same work without the sandbox: no such model"},
	} {
		if err := Unfinished(c.inside, c.free, c.calls); err == nil || err.Error() != c.want {
			t.Errorf("%+v: %v", c, err)
		}
	}
	if err := Unfinished(nil, nil, 5); err != nil {
		t.Error(err)
	}
}

func TestTheResultSchemaKnowsEveryLimitAndVerdict(t *testing.T) {
	raw, err := os.ReadFile("../../../schemas/envelope.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties struct {
			Check struct {
				Properties struct {
					Verdict, Limit struct{ Enum []string }
				}
			} `json:"limit_check"`
		}
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	known := schema.Properties.Check.Properties
	limits := []string{}
	for limit := range maps.Keys(keptWords) {
		limits = append(limits, string(limit))
	}
	slices.Sort(limits)
	slices.Sort(known.Limit.Enum)
	if !slices.Equal(limits, known.Limit.Enum) {
		t.Errorf("peer can report %v, the schema allows %v", limits, known.Limit.Enum)
	}
	slices.Sort(known.Verdict.Enum)
	if want := []string{CantFinish.String(), Fail.String()}; !slices.Equal(want, known.Verdict.Enum) {
		t.Errorf("peer can report %v, the schema allows %v", want, known.Verdict.Enum)
	}
}
