package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

type StatusProbe func(context.Context, string, []string, string, []string) ([]byte, error)

const maxStatusBytes = 16 * 1024

type boundedStatusOutput struct {
	bytes.Buffer
	overflow bool
}

func (b *boundedStatusOutput) Write(p []byte) (int, error) {
	n := len(p)
	if room := maxStatusBytes - b.Len(); room < len(p) {
		if room > 0 {
			_, _ = b.Buffer.Write(p[:room])
		}
		b.overflow = true
		return n, nil
	}
	_, err := b.Buffer.Write(p)
	return n, err
}

func execStatusProbe(ctx context.Context, name string, args []string, dir string, env []string) ([]byte, error) {
	cmd := winshim.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.WaitDelay = 100 * time.Millisecond
	setProcessGroup(cmd)
	cmd.Cancel = func() error {
		killProcess(cmd)
		return nil
	}
	var stdout, stderr boundedStatusOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := startProcess(cmd); err != nil {
		return nil, err
	}
	defer releaseProcess(cmd)
	err := cmd.Wait()
	if stdout.overflow {
		return nil, fmt.Errorf("claude auth status output too large")
	}
	if said, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); err != nil && said != "" {
		err = fmt.Errorf("%w: %.200s", err, driver.RedactVendorLog(hideToken([]byte(said), sentToken(env))))
	}
	return stdout.Bytes(), err
}

func (d *Driver) PreflightSignIn(ctx context.Context, e *driver.Engagement) error {
	if d.cfg.SignInProbe != nil {
		return d.cfg.SignInProbe(ctx, e)
	}
	program := driver.RealCommand(d.Command("claude", d.cfg.Getenv))
	if program == "" {
		return nil // The job is refused next, with the way out.
	}
	probeCtx, cancel := context.WithTimeout(ctx, driver.SignInCheckTimeout)
	defer cancel()
	dir := envallow.ProbeDir(program)
	if dir == "" {
		dir = resolveDir(e)
	}
	raw, err := d.cfg.StatusProbe(probeCtx, program, []string{"auth", "status"}, dir, d.spawnEnv())
	var status struct {
		LoggedIn   *bool  `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	if json.Unmarshal(raw, &status) == nil && status.LoggedIn != nil {
		if !*status.LoggedIn {
			notSignedIn := "claude is not signed in; run `claude auth login` before retrying"
			if ignored := IgnoredSetupToken(d.environ()); ignored != "" {
				notSignedIn += ". " + ignored
			}
			return &driver.SignInError{Seat: d.Seat(), Code: driver.SignInNotSignedIn, Message: notSignedIn}
		}
		if err == nil && (status.AuthMethod == "claude.ai" || status.AuthMethod == "oauth_token") {
			return nil
		}
	}
	return driver.SignInCheckFailure(probeCtx, d.Seat(), err, &driver.SignInError{Seat: d.Seat(), Code: driver.SignInContract, Message: driver.StatusUnreadable("claude auth status", err)})
}
