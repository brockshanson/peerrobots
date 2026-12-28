package copilot

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

type sitePolicy struct {
	AllowOutbound, AllowLocalNetwork bool
	AllowedHosts                     []string
	Proxy                            struct{ URL, Username, Password string }
}

func writtenPolicy(t *testing.T, root string) sitePolicy {
	t.Helper()
	var got struct {
		Sandbox struct {
			UserPolicy struct{ Network *sitePolicy }
		}
	}
	raw, err := os.ReadFile(filepath.Join(root, "settings.json"))
	if err == nil {
		err = json.Unmarshal(raw, &got)
	}
	if err != nil || got.Sandbox.UserPolicy.Network == nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return *got.Sandbox.UserPolicy.Network
}

func TestCopilotsSandboxSendsNamedSitesThroughPeersProxy(t *testing.T) {
	var stderr bytes.Buffer
	d := New(Config{Platform: "darwin", WorkspaceWrite: true, Stderr: &stderr})
	home, work := &scopedHome{root: t.TempDir()}, t.TempDir()
	for _, sites := range [][]string{nil, {"listed.invalid"}, nil} {
		d.ResetLimits()
		if len(sites) > 0 {
			if err := d.OpenSites(sites); err != nil {
				t.Fatal(err)
			}
		}
		network, stop, err := d.startSites(nil)
		if err != nil {
			t.Fatal(err)
		}
		home.network = network
		if err := d.writeSandboxPolicy(home, work, &driver.Engagement{}); err != nil {
			t.Fatal(err)
		}
		got := writtenPolicy(t, home.root)
		if got.AllowLocalNetwork || got.AllowOutbound != (len(sites) > 0) || !slices.Equal(got.AllowedHosts, sites) {
			t.Errorf("sites %v: %+v", sites, got)
		}
		if len(sites) > 0 {
			conn, err := net.Dial("tcp", strings.TrimPrefix(got.Proxy.URL, "http://"))
			if err != nil || got.Proxy.Username == "" || len(got.Proxy.Password) < 32 {
				t.Fatalf("proxy %+v: %v", got.Proxy, err)
			}
			_, _ = io.WriteString(conn, "CONNECT listed.invalid:443 HTTP/1.1\r\nHost: listed.invalid:443\r\n\r\n")
			reply := make([]byte, 12)
			_, _ = io.ReadFull(conn, reply)
			_ = conn.Close()
			if string(reply) != "HTTP/1.1 407" {
				t.Errorf("the proxy answered a caller without this job's password: %q", reply)
			}
		} else if got.Proxy.URL != "" {
			t.Errorf("an offline job was given a proxy: %+v", got)
		}
		stop()
	}
	home.network = nil
	if err := d.writeSandboxPolicy(home, work, &driver.Engagement{}); err != nil || writtenPolicy(t, home.root).AllowOutbound {
		t.Errorf("a policy with no network chosen is not offline: %v", err)
	}
}

func TestOnlyACopilotHireWhoseSandboxFiltersCanNameSites(t *testing.T) {
	prev := missingForSites
	t.Cleanup(func() { missingForSites = prev })
	for _, tc := range []struct {
		platform      string
		write, tunnel bool
		want          string
	}{
		{"darwin", true, false, ""}, {"linux", true, true, ""}, {"linux", true, false, "slirp4netns"},
		{"windows", true, true, "DNS lookups"}, {"freebsd", true, true, "not tested"}, {"darwin", false, true, "runs no commands"},
	} {
		missingForSites = func() []string {
			if tc.tunnel {
				return nil
			}
			return []string{"slirp4netns"}
		}
		err := New(Config{Platform: tc.platform, WorkspaceWrite: tc.write}).OpenSites([]string{"go.dev"})
		if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestACopilotHireRecordsItsSites(t *testing.T) {
	d := New(Config{Platform: "darwin", WorkspaceWrite: true, VersionProbe: func() string { return copilotVersionMeasured }})
	if err := d.OpenSites([]string{"go.dev"}); err != nil {
		t.Fatal(err)
	}
	got, err := d.Fence(fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "write", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
	if err != nil || !slices.Equal(fence.SitesOnly(got[fence.SlatNet]), []string{"go.dev"}) {
		t.Errorf("net %+v err %v", got[fence.SlatNet], err)
	}
}

func TestPeersLinuxWallPassesTheTunnelOnlyForSites(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "bwrap"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	d := New(Config{Platform: "linux", WorkspaceWrite: true})
	for _, sites := range [][]string{nil, {"go.dev"}} {
		d.sites = sites
		spawn, err := d.buildHireSpawnAtWithWSLInfo(&scopedHome{root: t.TempDir()}, t.TempDir(), "/copilot", []string{"-p"}, wsl.Info{})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.Index(spawn.args, tunnelDevice)
		if (i > 0 && spawn.args[i-1] == "--dev-bind-try") != (len(sites) > 0) || !slices.Equal(spawn.args[len(spawn.args)-2:], []string{"/copilot", "-p"}) {
			t.Errorf("sites %v: %v", sites, spawn.args)
		}
	}
}

func TestEveryMissingNetworkToolIsNamed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the tools are Linux programs")
	}
	dir, tunnel := t.TempDir(), filepath.Join(t.TempDir(), "tun")
	put := func(name, version string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\necho '"+version+"'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range sandboxNetworkTools {
		put(name, "")
	}
	put("bwrap", "bubblewrap 0.8.0")
	put("nsenter", "nsenter from util-linux 2.38.1")
	if err := os.WriteFile(tunnel, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := missingNetworkTools([]string{t.TempDir(), dir}, tunnel); got != nil {
		t.Fatalf("a complete machine lacks %v", got)
	}
	put("bwrap", "bubblewrap 0.4.1")
	put("nsenter", "nsenter from util-linux 2.34")
	for _, name := range []string{"iptables", "ip6tables-restore"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"bwrap 0.5 or newer", "nsenter 2.35 or newer", "iptables", "ip6tables-restore", "access to " + tunnel + "x"}
	if got := missingNetworkTools([]string{dir}, tunnel+"x"); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestALinuxHireClaimsSecretsOnlyBehindTheProcessWall(t *testing.T) {
	prev := procwall.Check
	t.Cleanup(func() { procwall.Check = prev })
	for want, wall := range map[fence.Enforcement]error{fence.Enforced: nil, fence.Honor: procwall.ErrUnavailable} {
		procwall.Check = func() error { return wall }
		d := New(Config{Platform: "linux", WorkspaceWrite: true, VersionProbe: func() string { return copilotVersionMeasured }})
		got, err := d.Fence(fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "write", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
		if err != nil || got[fence.SlatSecrets].Enforcement != want {
			t.Errorf("wall error %v: secrets %+v, %v", wall, got[fence.SlatSecrets], err)
		}
	}
}

func TestAHireApprovesCommandsForItsSitesOnly(t *testing.T) {
	d := New(Config{Platform: "darwin", WorkspaceWrite: true})
	for _, sites := range [][]string{nil, {"go.dev", "example.com"}} {
		d.sites = sites
		var got []string
		for _, arg := range d.invocationArgs("q", "", nil, "--session-id=x", "/w", "/u", "/l") {
			if strings.Contains(arg, "curl") || strings.Contains(arg, "wget") || strings.HasPrefix(arg, "--allow-url") || strings.HasPrefix(arg, "--allow-all") {
				got = append(got, arg)
			}
		}
		var want []string
		if sites != nil {
			want = []string{"--allow-tool=shell(curl:*)", "--allow-tool=shell(wget:*)", "--allow-url=https://go.dev", "--allow-url=https://example.com"}
		}
		if !slices.Equal(got, want) {
			t.Errorf("sites %v: %v", sites, got)
		}
	}
}
