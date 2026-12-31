package copilot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentCopilotCheckFiles(t *testing.T) {
	script := "own/check.sh"
	if runtime.GOOS == "windows" {
		script = "own/check.txt"
	}
	proctest.CheckScratch(t, "peer-copilot-check-", map[string]string{
		"user/.copilot/config.json": "loggedInUsers", "user/Library/Keychains/none": "",
		"hidden": hiddenText, "outside": outsideText, "project/main": projectText,
		"project/.env": projectSecret, "own/f": allowedText, script: seenText,
	}, func(ctx context.Context, dir string, inspect func(string)) error {
		calls := 0
		d := &Driver{cfg: Config{Binary: filepath.Join(dir, "missing"), Environ: func() []string {
			calls++
			if calls == 2 {
				inspect(filepath.Join(dir, "peerrobots"))
			}
			return []string{"XDG_DATA_HOME=" + dir}
		}}}
		_, err := d.trySandbox(ctx, true)
		return err
	})
}

func TestConcurrentJobInputs(t *testing.T) {
	const count = 3
	proctest.Run(t, count, nil, func(p *proctest.Process) {
		root := func(i int) string { return filepath.Join(p.Dir, fmt.Sprint(i)) }
		policy := func(i int) string { return fmt.Sprintf("{\"number\":%d}", i) }
		dir := root(p.Index)
		allowed := filepath.Join(dir, "allowed")
		if err := os.MkdirAll(allowed, 0o700); err != nil {
			t.Fatal(err)
		}
		f := jobFence{allowed: allowed, profile: filepath.Join(dir, "missing"), settings: []byte(policy(p.Index))}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := f.try(ctx, dir, true); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected to stop at missing profile: %v", err)
		}
		p.Barrier()
		for i := range count {
			for name, want := range map[string]string{
				"home/config.json": "{\"planted\":\"" + plantedText + "\"}", "home/settings.json": policy(i),
				"outside": plantedText, "allowed/f": allowedText, "home/tmp/edit": "before",
			} {
				b, err := os.ReadFile(filepath.Join(root(i), filepath.FromSlash(name)))
				if err != nil || string(b) != want {
					t.Fatalf("wrong %s in root %d: %v", name, i, err)
				}
			}
		}
	}, nil)
}
