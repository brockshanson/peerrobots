package codex

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentCodexCheckFiles(t *testing.T) {
	proctest.CheckScratch(t, "peer-codex-check-", map[string]string{
		"work/image.png": plantedImage, "image.png": plantedImage, "outside": outsideText,
		"hidden": plantedText, "project/main": projectText, "project/.env": projectSecret, "codex/config.toml": "",
	}, func(ctx context.Context, dir string, inspect func(string)) error {
		d := &Driver{cfg: Config{Getenv: func(name string) string { return map[string]string{"XDG_DATA_HOME": dir}[name] }, Hidden: func() (hidden.Files, error) {
			inspect(filepath.Join(dir, "peerrobots"))
			return hidden.Files{}, ctx.Err()
		}}}
		_, err := d.tryJob(ctx, launchPlan{env: []string{"HOME=" + dir}, program: filepath.Join(dir, "missing")}, true)
		return err
	})
}
