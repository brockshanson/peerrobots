//go:build darwin

package claude

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/testutil/layouts"
)

func TestClaudeWorksInEveryKindOfProjectFolder(t *testing.T) {
	offlineClaude(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for kind, folder := range layouts.Projects(t, home) {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			l := &claudeLab{home: home}
			server := httptest.NewServer(l)
			defer server.Close()
			l.url = server.URL
			d := New(Config{Runner: l, BlobRoot: t.TempDir(), Hidden: func() (hidden.Files, error) { return hidden.Files{}, nil }})
			if !d.ReadProject() {
				t.Fatal("the project limit was refused")
			}
			place, err := project.Find(folder, home)
			if err != nil || place == nil {
				t.Fatal(place, err)
			}
			view, err := project.Look(*place, filepath.Join(place.Dir, ".peerrobots"))
			if err != nil {
				t.Fatal(err)
			}
			own := filepath.Join(place.Dir, ".peerrobots", "scratch", "eng_01abc")
			if err := os.MkdirAll(own, 0o700); err != nil {
				t.Fatal(err)
			}
			e := &driver.Engagement{EngagementID: "eng_01abc", Workdir: &own, Project: &view, OwnScratch: true}
			search := toolCall{"Grep", map[string]string{"pattern": "MAGENTA", "path": place.Dir, "output_mode": "content"}}
			for turn := 1; turn <= 2; turn++ {
				start := d.invoke
				if turn == 2 {
					start = d.resume
				}
				l.calls = append(l.calls, search)
				e.Turn = turn
				env, err := start(t.Context(), e, "go")
				if err != nil || env.Error != nil {
					t.Fatalf("turn %d: %v %+v", turn, err, env.Error)
				}
				if n := len(l.outputs); n != turn || !strings.Contains(l.outputs[n-1], "MAGENTA") {
					t.Errorf("turn %d: %q", turn, l.outputs)
				}
				e.Continuation = &driver.EngagementContinuation{Kind: string(env.Continuation.Kind), ID: env.Continuation.ID}
			}
		})
	}
}
