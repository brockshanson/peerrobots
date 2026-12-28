package hidden

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const plainSignIn = `{"authTokens":{"https://github.com:x":"made-up"}}`

func TestCopiesOfCopilotsSignInAreHidden(t *testing.T) {
	for name, tc := range map[string]struct {
		user, session string
		want          bool
	}{
		"a sign-in in a plain file": {user: plainSignIn, want: true},
		"a copy left behind":        {user: `{}`, session: plainSignIn, want: true},
		"a sign-in in the keychain": {user: `{}`, session: `{}`},
	} {
		t.Run(name, func(t *testing.T) {
			state := filepath.Join(realTemp(t), "state")
			home, getenv := world(t, "", map[string]string{"PEERROBOTS_DIR": state})
			write(t, filepath.Join(home, ".copilot", "config.json"), tc.user)
			sessions := filepath.Join(state, "copilot-sessions")
			if tc.session != "" {
				write(t, filepath.Join(sessions, "old", "config.json"), tc.session)
			}
			for _, goos := range []string{"darwin", "linux"} {
				files, err := Load(getenv, goos)
				if err != nil {
					t.Fatal(err)
				}
				if got := slices.Contains(files.Paths, sessions); got != tc.want {
					t.Errorf("%s: hidden %v, want %v", goos, got, tc.want)
				}
			}
		})
	}
}

func TestAroundKeepsAProgramsOwnHomeOpen(t *testing.T) {
	state := filepath.Join(realTemp(t), "state")
	home, getenv := world(t, "hidden:\n  also: ["+filepath.Dir(state)+"]\n", map[string]string{"PEERROBOTS_DIR": state})
	write(t, filepath.Join(home, ".copilot", "config.json"), plainSignIn)
	sessions := filepath.Join(state, "copilot-sessions")
	other := filepath.Join(sessions, "other", "config.json")
	for _, path := range []string{other, filepath.Join(sessions, "own", "config.json"), filepath.Join(sessions, "third", "config.json")} {
		write(t, path, plainSignIn)
	}
	write(t, filepath.Join(sessions, "third", "config.json"), `{}`)
	files, err := Load(getenv, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	got := files.Around(filepath.Join(sessions, "own")).Paths
	if slices.Contains(got, sessions) || !slices.Contains(got, other) || slices.Contains(got, filepath.Join(sessions, "own", "config.json")) || slices.Contains(got, filepath.Join(sessions, "third", "config.json")) {
		t.Errorf("beside its own home: %q", got)
	}
	if !slices.Contains(got, filepath.Dir(state)) {
		t.Error("Around opened a place that the policy closes")
	}
	if elsewhere := files.Around(home).Paths; !slices.Contains(elsewhere, sessions) {
		t.Error("the sessions are open to a program that lives elsewhere")
	}
}

func TestCopiesStayListedUnderAnUnusualFolderName(t *testing.T) {
	state := filepath.Join(realTemp(t), "work (old)", "state")
	home, getenv := world(t, "", map[string]string{"PEERROBOTS_DIR": state})
	write(t, filepath.Join(home, ".copilot", "config.json"), plainSignIn)
	own := filepath.Join(state, "copilot-sessions", "own")
	write(t, filepath.Join(state, "copilot-sessions", "other", "config.json"), plainSignIn)
	write(t, filepath.Join(own, "f"), "")
	files, err := Load(getenv, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range []Files{files, files.Around(own)} {
		if rules, err := list.Rules(""); err != nil || len(rules) != len(list.Paths) {
			t.Errorf("%d rules for %d places, %v", len(rules), len(list.Paths), err)
		}
	}
	if !slices.Contains(files.Paths, filepath.Dir(own)) {
		t.Error("the folder is not listed")
	}
	files.Paths = []string{filepath.Dir(own) + "\n"}
	files.copies = files.Paths
	if _, err := files.Rules(""); err == nil || !strings.Contains(err.Error(), "PEERROBOTS_DIR") {
		t.Errorf("a copy that cannot be hidden: %v", err)
	}
}
