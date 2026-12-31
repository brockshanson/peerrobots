package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentGeminiCheckFiles(t *testing.T) {
	files := map[string]string{
		"work/given": allowedText, "outside": plantedText, "project/main": projectText, "project/.env": projectSecret,
		"work/.agents/hooks.json": "ran-hook", "work/.agents/plugins/p/plugin.json": "\"p\"",
		"work/.agents/plugins/p/hooks.json": "ran-plugin", "work/.agents/mcp_config.json": "ran-server",
	}
	if tmpdirPlatform == "windows" {
		maps.DeleteFunc(files, func(name, _ string) bool { return strings.HasPrefix(name, "work/.agents/") })
	}
	proctest.CheckScratch(t, "peer-agy-check-", files, func(ctx context.Context, dir string, inspect func(string)) error {
		d := &Driver{cfg: Config{Getenv: func(name string) string {
			switch name {
			case "XDG_DATA_HOME":
				return dir
			case agyBinEnv:
				base := filepath.Join(dir, "peerrobots")
				if tmpdirPlatform == "windows" {
					base = os.TempDir()
				}
				inspect(base)
				return filepath.Join(dir, "missing")
			}
			return ""
		}}}
		_, err := d.tryJob(ctx, filepath.Join(dir, "missing"), true)
		return err
	})
}

func TestConcurrentCheckHomes(t *testing.T) {
	const count = 3
	proctest.Run(t, count, nil, func(p *proctest.Process) {
		home := func(i int) string { return filepath.Join(p.Dir, fmt.Sprint(i)) }
		dir := home(p.Index)
		settings := filepath.Join(dir, filepath.FromSlash(settingsRelPath))
		if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(settings, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		profile := filepath.Join(dir, "probe.sb")
		if err := os.WriteFile(profile, []byte("(version 1)"), 0o600); err != nil {
			t.Fatal(err)
		}
		env := []string{"HOME=" + dir}
		args := []string{"-f", profile, "missing"}
		switch tmpdirPlatform {
		case "linux":
			args = []string{"--", "missing"}
		case "windows":
			args = []string{"--sandbox"}
		}
		read := func(i int, file string) string {
			b, err := os.ReadFile(filepath.Join(home(i), filepath.FromSlash(file)))
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		for stage, runner := range []Runner{
			scriptedRunner{Runner: &fakeRunner{}},
			checkRunner{Runner: &fakeRunner{}, fenced: true, cert: []byte(dir), writes: dir},
		} {
			if _, err := runner.Run(t.Context(), "missing", args, dir, env, &bytes.Buffer{}, nil, nil); err != nil {
				t.Fatal(err)
			}
			p.Barrier()
			for i := range count {
				if read(i, oauthTokenRelPath) != standInToken || read(i, ".gemini/antigravity-unified-session") != "" {
					t.Fatalf("invalid stand-in login in %d at stage %d", i, stage)
				}
				if stage == 1 {
					var settings struct{ Permissions struct{ Allow []string } }
					err := json.Unmarshal([]byte(read(i, settingsRelPath)), &settings)
					if err != nil || !slices.Contains(settings.Permissions.Allow, "write_file("+filepath.ToSlash(home(i))+")") && tmpdirPlatform != "darwin" || len(settings.Permissions.Allow) == 0 {
						t.Fatalf("misdirected settings in %d: %q, %v", i, settings.Permissions.Allow, err)
					}
					if tmpdirPlatform != "windows" && read(i, "check.pem") != home(i) {
						t.Fatalf("misdirected certificate in %d", i)
					}
				}
			}
			p.Barrier()
			for _, name := range []string{oauthTokenRelPath, ".gemini/antigravity-unified-session"} {
				if err := os.Remove(filepath.Join(dir, filepath.FromSlash(name))); err != nil {
					t.Fatal(err)
				}
			}
		}
	}, nil)
}
