//go:build !windows

package codex

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func serverLister(t *testing.T, turnsOff string) (program, settings string, env []string) {
	t.Helper()
	dir := t.TempDir()
	settings = filepath.Join(dir, "settings")
	if err := os.Mkdir(settings, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"settings/config.toml": "",
		"codex": "#!/bin/sh\n[ \"$1 $2 $3\" = 'mcp list --json' ] && [ -z \"$OPENAI_API_KEY\" ] && [ \"$CODEX_HOME\" != /the/own/home ] && [ -d \"$CODEX_HOME\" ] || exit 1\n" +
			"case \"$5\" in\n'mcp_servers={\"corp\"={enabled=false},\"we ird.x\"={enabled=false}}') " + turnsOff + ";;\n'') corp=true weird=true;;\n*) exit 1;;\nesac\n" +
			`echo '[{"name":"corp","enabled":'$corp'},{"name":"we ird.x","enabled":'$weird'},{"name":"quiet","enabled":false}]'` + "\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "codex"), settings, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "CODEX_HOME=/the/own/home", "OPENAI_API_KEY=made-up"}
}

func TestTheComputersToolServersAreTurnedOff(t *testing.T) {
	off := []string{"-c", `mcp_servers={"corp"={enabled=false},"we ird.x"={enabled=false}}`}
	for name, c := range map[string]struct {
		turnsOff, settings string
		args               []string
		warns              string
	}{
		"off":              {turnsOff: "corp=false weird=false", args: off},
		"one stays on":     {turnsOff: "corp=false weird=true", args: off, warns: toolServersOn + "we ird.x"},
		"setting refused":  {turnsOff: "exit 1", warns: toolServersOn + "corp, we ird.x"},
		"no such settings": {turnsOff: "exit 1", settings: "missing"},
	} {
		program, settings, env := serverLister(t, c.turnsOff)
		args, warning := toolServersOff(t.Context(), program, env, filepath.Join(settings, c.settings))
		if !slices.Equal(args, c.args) || warning != c.warns {
			t.Errorf("%s: %q, warning %q", name, args, warning)
		}
	}
	_, settings, env := serverLister(t, "")
	if args, warning := toolServersOff(t.Context(), filepath.Join(settings, "missing"), env, settings); args != nil || !strings.Contains(warning, "Codex did not list them") || !strings.Contains(warning, settings) {
		t.Errorf("Codex lists nothing: %q, warning %q", args, warning)
	}
}

func TestAToolServerThatStaysOnIsReported(t *testing.T) {
	program, settings, env := serverLister(t, "corp=false weird=true")
	d := splitDriver(t, "darwin", &fakeRunner{})
	d.limitSecrets, d.settings = true, settings
	var printed bytes.Buffer
	d.cfg.Stderr = &printed
	var ran launchPlan
	d.startSplit = func(_ context.Context, _ *Driver, plan launchPlan) (launch, error) { ran = plan; return launch{}, nil }
	if _, err := d.prepareLaunch(t.Context(), launchPlan{program: program, env: env, args: []string{"exec"}}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ran.args, append(slices.Clone(ran.off), "exec")) || len(ran.off) != 2 {
		t.Errorf("the job runs %q and the check turns off %q", ran.args, ran.off)
	}
	want := envelope.Warning{Code: envelope.WarningCodeToolServers, Message: toolServersOn + "we ird.x"}
	if got := d.recordUntested(&envelope.Envelope{}).Warnings; !slices.Contains(got, want) || !strings.Contains(printed.String(), want.Message) {
		t.Errorf("the result warns %v and peer printed %q", got, printed.String())
	}
}
