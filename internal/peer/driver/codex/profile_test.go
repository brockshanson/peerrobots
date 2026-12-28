package codex

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
)

func requireSandbox(t *testing.T, args []string, mode string) {
	t.Helper()
	flag := slices.Index(args, "--sandbox")
	parent := ":read-only"
	if mode == "workspace-write" {
		parent = ":workspace"
	}
	profile := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, `permissions.peer={extends="`+parent+`"`) })
	if profile < 1 || args[profile-1] != "-c" || !strings.Contains(args[profile], "network={enabled=false}") || !slices.Contains(args, `default_permissions="peer"`) {
		t.Fatalf("want the %s permission profile with no network in %q", parent, args)
	}
	if flag >= 0 || strings.Contains(strings.Join(args, " "), "sandbox_mode") {
		t.Fatalf("--sandbox turns the profile off: %q", args)
	}
}

func TestEveryTurnHidesTheFiles(t *testing.T) {
	wd, thread := t.TempDir(), "t1"
	files := func() (hidden.Files, error) {
		return hidden.Files{Paths: []string{"/h/.ssh", "/h/App Support/x"}}, nil
	}
	fail := func() (hidden.Files, error) { return hidden.Files{}, errors.New("bad policy") }
	for _, write := range []bool{false, true} {
		for _, resume := range []bool{false, true} {
			turn := func(source hidden.Source, platform string) (*fakeRunner, *envelope.Envelope) {
				fr := &fakeRunner{}
				d := New(Config{Runner: fr, BlobRoot: t.TempDir(), WorkspaceWrite: write, Hidden: source})
				d.platform = platform
				e := &driver.Engagement{EngagementID: "e1", Turn: 1, Workdir: &wd, Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &thread}}
				run := d.Invoke
				if resume {
					run = d.Resume
				}
				env, err := run(context.Background(), e, "q")
				if err != nil {
					t.Fatal(err)
				}
				return fr, env
			}
			for _, platform := range []string{"darwin", "linux"} {
				if fr, _ := turn(files, platform); !strings.Contains(strings.Join(fr.gotArgs, " "), `"/h/.ssh"="deny","/h/App Support/x"="deny"`) {
					t.Errorf("%s write=%v resume=%v: files not hidden in %q", platform, write, resume, fr.gotArgs)
				}
			}
			fr, _ := turn(files, "windows")
			if args := strings.Join(fr.gotArgs, " "); !strings.Contains(args, `"/h/.ssh"="deny","/h/App Support/x"="deny"`) || !strings.Contains(args, `windows.sandbox="mxc"`) || strings.Contains(args, "--sandbox") || strings.Contains(args, "slash_tmp") {
				t.Errorf("windows write=%v resume=%v: %q", write, resume, fr.gotArgs)
			}
			if fr, env := turn(fail, "darwin"); env.Status != envelope.StatusError || fr.gotArgs != nil {
				t.Errorf("write=%v resume=%v: started without a list: %q", write, resume, fr.gotArgs)
			}
		}
	}
}
