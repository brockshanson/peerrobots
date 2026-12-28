package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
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
	var stdout boundedStatusOutput
	cmd.Stdout = &stdout
	if err := startProcess(cmd); err != nil {
		return nil, err
	}
	defer releaseProcess(cmd)
	err := cmd.Wait()
	if stdout.overflow {
		return nil, fmt.Errorf("claude auth status output too large")
	}
	return stdout.Bytes(), err
}

func (d *Driver) PreflightSignIn(ctx context.Context, e *driver.Engagement) error {
	if d.cfg.SignInProbe != nil {
		return d.cfg.SignInProbe(ctx, e)
	}
	probeCtx, cancel := context.WithTimeout(ctx, driver.SignInCheckTimeout)
	defer cancel()
	raw, err := d.cfg.StatusProbe(probeCtx, d.Command("claude", d.cfg.Getenv), []string{"auth", "status"}, resolveDir(e), d.spawnEnv())
	var status struct {
		LoggedIn   *bool  `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	if json.Unmarshal(raw, &status) == nil && status.LoggedIn != nil {
		if !*status.LoggedIn {
			return &driver.SignInError{Seat: d.Seat(), Code: driver.SignInNotSignedIn, Message: "claude is not signed in; run `claude auth login` before retrying"}
		}
		if err == nil && (status.AuthMethod == "claude.ai" || status.AuthMethod == "oauth_token") {
			return nil
		}
	}
	return driver.SignInCheckFailure(probeCtx, d.Seat(), err, &driver.SignInError{Seat: d.Seat(), Code: driver.SignInContract, Message: "claude auth status was unavailable or unrecognised; refusing to start a provider leg"})
}
