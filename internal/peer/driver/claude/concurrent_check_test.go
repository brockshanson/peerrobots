package claude

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentClaudeCheckFiles(t *testing.T) {
	proctest.CheckScratch(t, "peer-claude-check-", map[string]string{
		"work/given": allowedText, "outside": plantedText, "work/hidden": plantedText,
		"project/main": allowedText, "project/keys": plantedText, "home/.claude/.claude.json": "hasTrustDialogAccepted",
		"work/.claude/settings.json": "ran-hook", "project/.claude/settings.json": "ran-hook",
		"work/.mcp.json": "ran-server", "project/.mcp.json": "ran-server",
	}, func(ctx context.Context, dir string, inspect func(string)) error {
		d := &Driver{rules: &policy{}, cfg: Config{Getenv: func(string) string { return "" }, Hidden: func() (hidden.Files, error) {
			inspect(os.TempDir())
			return hidden.Files{}, ctx.Err()
		}}}
		_, err := d.tryJob(ctx, filepath.Join(dir, "missing"), true)
		return err
	})
}
