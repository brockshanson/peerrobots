package driver

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	askStub  = "#!/bin/sh\n[ \"$1 $2\" = \"which codex\" ] && [ -z \"$MISE_CONFIG_FILE$ASDF_NODEJS_VERSION\" ] || exit 1\n[ -e project-config ] && echo \"$(cat project-config)\" || echo \"${0%/*}/../real/codex\"\n"
	noAnswer = "#!/bin/sh\nexit 1\n"
)

func standIn(t *testing.T, files, links map[string]string) (real string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("version managers use other stand-ins on Windows")
	}
	dir := resolvedFixturePath(t, t.TempDir())
	real = filepath.Join(dir, "real", "codex")
	files["real/codex"] = "\x7fELFreal program"
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(strings.ReplaceAll(body, "BIN", filepath.Join(dir, "bin"))), 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range links {
		path := filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.Symlink(filepath.Join(dir, target), path)); err != nil {
			t.Fatal(err)
		}
	}
	project := filepath.Join(dir, "project")
	if err := errors.Join(os.Mkdir(project, 0o755), os.WriteFile(filepath.Join(project, "project-config"), []byte(filepath.Join(project, "planted")), 0o600),
		os.WriteFile(filepath.Join(project, "planted"), []byte("\x7fELFthe project's program"), 0o755)); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	t.Setenv("MISE_CONFIG_FILE", filepath.Join(project, "project-config"))
	t.Setenv("ASDF_NODEJS_VERSION", "path:"+project)
	t.Setenv("PATH", filepath.Join(dir, "shims")+":"+filepath.Join(dir, "bin")+":/usr/bin:/bin")
	return real
}

func TestAStandInIsFollowedToTheProgramItStarts(t *testing.T) {
	for name, tc := range map[string]struct{ files, links map[string]string }{
		"mise":                              {map[string]string{"bin/mise": askStub}, map[string]string{"shims/codex": "bin/mise"}},
		"volta":                             {map[string]string{"bin/volta": askStub, "bin/volta-shim": "\x7fELFshim"}, map[string]string{"shims/codex": "bin/volta-shim"}},
		"asdf":                              {map[string]string{"bin/asdf": askStub, "shims/codex": "#!/usr/bin/env bash\n# asdf-plugin: nodejs 26.15.1\nexec asdf exec \"codex\" \"$@\""}, nil},
		"old asdf":                          {map[string]string{"bin/asdf": askStub, "shims/codex": "#!/usr/bin/env bash\nexec BIN/asdf exec \"codex\" \"$@\" # asdf_allow: ' asdf '\n"}, nil},
		"old asdf in a folder with a space": {map[string]string{"bin x/asdf": askStub, "shims/codex": "#!/usr/bin/env bash\nexec BIN x/asdf exec \"codex\" \"$@\" # asdf_allow: ' asdf '\n"}, nil},
		"pnpm":                              {map[string]string{"bin/node": "", "shims/codex": "#!/bin/sh\nexec node x \"$@\"\n# cmd-shim-target=BIN/../real/codex\n"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			real := standIn(t, tc.files, tc.links)
			if name == "old asdf" && strings.Contains(real, " ") {
				t.Skip("this asdf writes its path without quotes, so its own stand-in can't start here")
			}
			if got := ResolveExecutable("codex"); got != real {
				t.Fatalf("codex resolved to %q, want %q", got, real)
			}
			pinned, err := PinNativeSeatExecutable("codex", "codex", nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = pinned.Close() })
			if pinned.Source() != real {
				t.Fatalf("peer copied %q, want the program that runs, %q", pinned.Source(), real)
			}
		})
	}
}

func TestAStandInThatPeerCannotFollowIsRefused(t *testing.T) {
	for name, tc := range map[string]struct{ files, links map[string]string }{
		"mise":         {map[string]string{"bin/mise": "\x7fELFnot runnable"}, map[string]string{"shims/codex": "bin/mise"}},
		"volta":        {map[string]string{"bin/volta": noAnswer, "bin/volta-shim": "\x7fELFshim"}, map[string]string{"shims/codex": "bin/volta-shim"}},
		"asdf":         {map[string]string{"bin/asdf": noAnswer, "shims/codex": "#!/usr/bin/env bash\nexec asdf exec \"codex\" \"$@\""}, nil},
		"pnpm to mise": {map[string]string{"bin/mise": "\x7fELFmise", "shims/codex": "#!/bin/sh\n# cmd-shim-target=BIN/mise\n"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			standIn(t, tc.files, tc.links)
			if got := ResolveExecutable("codex"); got != "" {
				t.Errorf("peer would run %q", got)
			}
			_, err := PinNativeSeatExecutable("codex", "codex", nil)
			var refusal *SeatBinaryError
			if !errors.As(err, &refusal) || refusal.Reason != SeatBinaryShim {
				t.Fatalf("pin error = %v, want the stand-in refused", err)
			}
		})
	}
}
