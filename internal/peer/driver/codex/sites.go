package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/sitepipe"
	"github.com/peerrobots/peerrobots/internal/peer/siteproxy"
)

const codexOwnSites = "chatgpt.com,.openai.com"

const networkOff = "{enabled=false}"

var _ driver.SiteOpener = (*Driver)(nil)

func (d *Driver) OpenSites(sites []string) error {
	platform := d.targetPlatform()
	if platform != "darwin" && platform != "linux" && platform != "windows" {
		return errors.New("peer has not tested Codex's site list on this system")
	}
	if d.shellOff() {
		return errors.New("Codex runs no commands here while web is on, so nothing would use them; drop web or the sites")
	}
	for _, site := range sites {
		if ownSite(site) {
			return fmt.Errorf("Codex reaches %s itself, outside peer's proxy, so peer cannot hold its commands there", site)
		}
	}
	d.sites = sites
	return nil
}

func ownSite(site string) bool {
	return slices.ContainsFunc([]string{"chatgpt.com", "openai.com"}, func(own string) bool {
		return site == own || strings.HasSuffix(site, "."+own)
	})
}

func (d *Driver) networkArgs() (rule string, flags []string) {
	if len(d.sites) == 0 || d.targetPlatform() == "windows" {
		return networkOff, d.hookArgs
	}
	allow := make([]string, len(d.sites))
	for i, site := range d.sites {
		allow[i] = strconv.Quote(site) + `="allow"`
	}
	return fmt.Sprintf("{enabled=true,domains={%s},enable_socks5=false,allow_local_binding=false,allow_upstream_proxy=true}", strings.Join(allow, ",")),
		[]string{"-c", "features.network_proxy=true"}
}

// Codex's own site list ignores ports, so peer's proxy comes after it.
func (d *Driver) startSiteProxy(env []string) ([]string, func(), error) {
	if len(d.sites) == 0 {
		return env, func() {}, nil
	}
	if d.helper != nil {
		return env, func() {}, nil
	}
	proxy, err := siteproxy.Start(siteproxy.Config{Hosts: d.sites, Log: siteproxy.PrintRefusals(d.cfg.Stderr, "codex")})
	if err != nil {
		return nil, nil, fmt.Errorf("codex: %w", err)
	}
	return append(env, "HTTPS_PROXY="+proxy.URL(), "HTTP_PROXY="+proxy.URL(), "NO_PROXY="+codexOwnSites), func() { _ = proxy.Close() }, nil
}

func (d *Driver) openHelper(ctx context.Context, program string) (func(), error) {
	if len(d.sites) == 0 || d.targetPlatform() != "windows" {
		return func() {}, nil
	}
	root, log := sitepipe.Root(d.cfg.Getenv), d.siteLog
	if log == nil {
		log = siteproxy.PrintRefusals(d.cfg.Stderr, "codex")
		if err := sitepipe.Check(ctx, d.cfg.Stderr, root, "codex "+program, d.scriptedTurn); err != nil {
			return nil, fmt.Errorf("codex: named sites: %w", err)
		}
	}
	helper, err := sitepipe.Open(sitepipe.Config{
		Sites: d.sites, Root: root, Log: log,
		Warn: func(what string) { fmt.Fprintln(d.cfg.Stderr, "peer: "+what) },
	})
	if err != nil {
		return nil, fmt.Errorf("codex: named sites: %w", err)
	}
	hook, err := helper.CodexArgs()
	if err != nil {
		helper.Close()
		return nil, fmt.Errorf("codex: named sites: %w", err)
	}
	d.helper, d.hookArgs = helper, hook
	return func() { helper.Close(); d.helper, d.hookArgs = nil, nil }, nil
}

func (d *Driver) scriptedTurn(ctx context.Context, model *sitepipe.Model, log func(siteproxy.Event)) error {
	home, err := os.MkdirTemp("", "peer-site-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	dir := filepath.Join(home, "job")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	stand := *d
	stand.sites, stand.siteLog, stand.helper, stand.hookArgs = []string{"listed.invalid"}, log, nil, nil
	stand.cfg.CodexHome, stand.cfg.Stderr, stand.cfg.TelemetryEmitter, stand.cfg.ProviderPidCallback = filepath.Join(home, "codex"), io.Discard, nil, nil
	stand.cfg.BlobRoot, stand.cfg.Runner = filepath.Join(home, "blobs"), scriptedRunner{d.cfg.Runner, model.URL}
	if err := os.Mkdir(stand.cfg.CodexHome, 0o700); err != nil {
		return err
	}
	result, err := stand.invoke(ctx, &driver.Engagement{EngagementID: "site-check", Workdir: &dir}, "check")
	if err == nil && result.Error != nil {
		err = errors.New(result.Error.Message)
	}
	return err
}

type scriptedRunner struct {
	Runner
	url string
}

func (r scriptedRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, tap *provstream.Tap, started func(int)) ([]byte, error) {
	if len(args) > 1 && args[0] == "exec" {
		args = slices.Insert(slices.Clone(args), 1, "-c", `model_provider="peer-check"`,
			"-c", fmt.Sprintf(`model_providers.peer-check={name="peer-check",base_url="%s/v1",wire_api="responses"}`, r.url))
	}
	return r.Runner.Run(ctx, name, args, dir, env, stderr, tap, started)
}

func (d *Driver) recordMissedSites(result *envelope.Envelope, stdout []byte) {
	if d.helper == nil || result == nil {
		return
	}
	result.Warnings = append(result.Warnings, d.helper.Missed(ranCommand(stdout), d.sites,
		"Try again, and use another agent if it happens twice.")...)
}

func tellOutput(e *driver.Engagement, stdout []byte) {
	if e.CommandOutput == nil {
		return
	}
	for line := range bytes.Lines(stdout) {
		var event struct {
			Item struct {
				Type   string `json:"type"`
				Output string `json:"aggregated_output"`
			} `json:"item"`
		}
		if json.Unmarshal(line, &event) == nil && event.Item.Type == "command_execution" && event.Item.Output != "" {
			e.CommandOutput(event.Item.Output)
		}
	}
}

func ranCommand(stdout []byte) bool {
	for line := range bytes.Lines(stdout) {
		var e struct {
			Type string `json:"type"`
			Item struct {
				Type   string `json:"type"`
				Status string `json:"status"`
			} `json:"item"`
		}
		if json.Unmarshal(line, &e) == nil && e.Type == "item.completed" && e.Item.Type == "command_execution" && e.Item.Status != "declined" {
			return true
		}
	}
	return false
}
