package claude

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"slices"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
)

func TestEveryTurnHidesTheFiles(t *testing.T) {
	id := "11111111-1111-4111-8111-111111111111"
	for _, resume := range []bool{false, true} {
		for _, broken := range []bool{false, true} {
			fr := &fakeRunner{}
			d := New(Config{Runner: fr, BlobRoot: t.TempDir(), Platform: "darwin", Hidden: func() (hidden.Files, error) {
				if broken {
					return hidden.Files{}, errors.New("bad policy")
				}
				return hidden.Files{Paths: []string{"/h/.ssh"}}, nil
			}})
			run := d.Invoke
			if resume {
				run = d.Resume
			}
			env, err := run(context.Background(), &driver.Engagement{EngagementID: "e1", Turn: 1, Continuation: &driver.EngagementContinuation{Kind: "session", ID: &id}}, "q")
			if err != nil {
				t.Fatal(err)
			}
			if broken {
				if env.Status != envelope.StatusError || fr.gotArgs != nil {
					t.Errorf("resume=%v: started without a list: %q", resume, fr.gotArgs)
				}
				continue
			}
			i := slices.Index(fr.gotArgs, "--settings")
			var got struct {
				Sandbox     struct{ Enabled bool }
				Permissions struct{ Deny []string }
			}
			if i < 0 || json.Unmarshal([]byte(fr.gotArgs[i+1]), &got) != nil || !got.Sandbox.Enabled || !slices.Equal(got.Permissions.Deny, []string{"Read(//h/.ssh)", "Read(//h/.ssh/**)"}) {
				t.Errorf("resume=%v: %q", resume, fr.gotArgs)
			}
		}
	}
}

func TestWindowsRulesNameTheDriveAsAFolder(t *testing.T) {
	d := New(Config{Runner: &fakeRunner{}, BlobRoot: t.TempDir(), Platform: "windows", Hidden: func() (hidden.Files, error) {
		return hidden.Files{Paths: []string{"C:/Users/x/.ssh"}}, nil
	}})
	args, err := d.turnArgs(&driver.Engagement{}, "m", "--session-id", "s", "q")
	want := `{"permissions":{"deny":["Read(//c/Users/x/.ssh)","Read(//c/Users/x/.ssh/**)"]}}`
	if i := slices.Index(args, "--settings"); err != nil || i < 0 || args[i+1] != want {
		t.Errorf("%q, %v", args, err)
	}
	if !d.HidesFiles() || !d.CanLimitReads() {
		t.Error("Windows does not offer the limits measured there")
	}
}

func TestAnUnusualNameIsAWildcardInClaudesRules(t *testing.T) {
	d := New(Config{Runner: &fakeRunner{}, BlobRoot: t.TempDir(), Platform: "darwin", Hidden: func() (hidden.Files, error) {
		return hidden.Files{Paths: []string{"/h/keys (old)"}}, nil
	}})
	args, err := d.turnArgs(&driver.Engagement{}, "m", "--session-id", "s", "q")
	if runtime.GOOS == "windows" {
		if err == nil {
			t.Error("started with a name that Windows rules were not tested with")
		}
	} else if err != nil || !slices.Contains(args, "Read(//h/keys ?old?/**)") {
		t.Errorf("%q, %v", args, err)
	}
}
