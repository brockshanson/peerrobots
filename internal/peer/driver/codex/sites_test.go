package codex

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func connectReply(proxy, target string) string {
	u, err := url.Parse(proxy)
	if err != nil {
		return err.Error()
	}
	conn, err := net.Dial("tcp4", u.Host)
	if err != nil {
		return err.Error()
	}
	defer func() { _ = conn.Close() }()
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n", target, target, base64.StdEncoding.EncodeToString([]byte(u.User.String())))
	line, _ := bufio.NewReader(conn).ReadString('\n')
	return line
}

func TestNamedSitesGoThroughPeersProxy(t *testing.T) {
	thread := "t1"
	for _, platform := range []string{"darwin", "linux"} {
		for _, resume := range []bool{false, true} {
			fr := &fakeRunner{}
			var env []string
			var replies [2]string
			fr.inspectRun = func(string, []string) {
				env = fr.gotEnv
				for i, target := range []string{"unlisted.invalid:443", "listed.invalid:80"} {
					replies[i] = connectReply(lastEnv(env, "HTTPS_PROXY"), target)
				}
			}
			d := New(Config{Runner: fr, BlobRoot: t.TempDir(), VersionProbe: func() string { return "codex-cli " + codexVersionMeasured }})
			d.platform = platform
			if err := d.OpenSites([]string{"listed.invalid"}); err != nil {
				t.Fatal(err)
			}
			run := d.Invoke
			if resume {
				run = d.Resume
			}
			if _, err := run(context.Background(), &driver.Engagement{EngagementID: "e1", Turn: 1, Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &thread}}, "q"); err != nil {
				t.Fatal(err)
			}
			args := strings.Join(fr.gotArgs, " ")
			if !strings.Contains(args, `network={enabled=true,domains={"listed.invalid"="allow"},enable_socks5=false,allow_local_binding=false,allow_upstream_proxy=true}`) || !slices.Contains(fr.gotArgs, "features.network_proxy=true") {
				t.Errorf("%s resume=%v: %s", platform, resume, args)
			}
			if !strings.Contains(replies[0], " 403 ") || !strings.Contains(replies[1], " 403 ") {
				t.Errorf("%s resume=%v: peer's proxy answered %q", platform, resume, replies)
			}
			if lastEnv(env, "HTTP_PROXY") != lastEnv(env, "HTTPS_PROXY") || lastEnv(env, "NO_PROXY") != codexOwnSites {
				t.Errorf("%s resume=%v: %q %q", platform, resume, lastEnv(env, "HTTP_PROXY"), lastEnv(env, "NO_PROXY"))
			}
			if got := connectReply(lastEnv(env, "HTTPS_PROXY"), "listed.invalid:443"); !strings.Contains(got, "refused") {
				t.Errorf("%s resume=%v: the proxy outlived the job: %q", platform, resume, got)
			}
			granted, err := d.Fence(fence.Request{fence.SlatFS: "readonly", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
			if err != nil || !slices.Equal(fence.SitesOnly(granted[fence.SlatNet]), []string{"listed.invalid"}) {
				t.Errorf("%s: net=%+v err=%v", platform, granted[fence.SlatNet], err)
			}
			d.ResetLimits()
			if _, err := run(context.Background(), &driver.Engagement{EngagementID: "e1", Turn: 1, Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &thread}}, "q"); err != nil {
				t.Fatal(err)
			}
			if args := strings.Join(fr.gotArgs, " "); !strings.Contains(args, "network={enabled=false}") || strings.Contains(args, "network_proxy") {
				t.Errorf("%s resume=%v: no sites, but %s", platform, resume, args)
			}
		}
	}
}

func lastEnv(env []string, key string) string {
	value := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			value = v
		}
	}
	return value
}

func TestCodexSaysWhyItCannotOpenASite(t *testing.T) {
	for _, tc := range []struct {
		platform, site, want string
		web                  bool
	}{
		{"darwin", "go.dev", "", false},
		{"linux", "go.dev", "", true},
		{"linux", "notopenai.com", "", false},
		{"windows", "go.dev", "", false}, {"freebsd", "go.dev", "not tested", false},
		{"darwin", "go.dev", "", true}, {"windows", "go.dev", "runs no commands", true},
		{"windows", "api.openai.com", "outside peer's proxy", false},
		{"linux", "api.openai.com", "outside peer's proxy", false},
		{"linux", "chatgpt.com", "outside peer's proxy", false},
	} {
		d := New(Config{})
		d.platform = tc.platform
		if tc.web {
			d.SearchWeb()
		}
		err := d.OpenSites([]string{tc.site})
		if (err == nil) != (tc.want == "") || err != nil && (!strings.Contains(err.Error(), tc.want) || len(d.sites) != 0) {
			t.Errorf("%+v: %v, sites %v", tc, err, d.sites)
		}
	}
}

func TestOnlyAWindowsJobWithSitesGetsTheHook(t *testing.T) {
	hook := []string{"-c", "features.hooks=true"}
	for _, tc := range []struct {
		platform string
		sites    []string
		want     bool
	}{{"windows", []string{"go.dev"}, true}, {"darwin", []string{"go.dev"}, false}, {"linux", []string{"go.dev"}, false}} {
		d := New(Config{})
		d.platform, d.sites, d.hookArgs = tc.platform, tc.sites, hook
		rule, flags := d.networkArgs()
		if got := strings.Contains(strings.Join(flags, " "), "features.hooks"); got != tc.want || tc.want && rule != networkOff {
			t.Errorf("%+v: network %s, flags %q", tc, rule, flags)
		}
	}
	d := New(Config{})
	d.platform, d.sites = "darwin", []string{"go.dev"}
	if stop, err := d.openHelper(t.Context(), "x"); err != nil || d.helper != nil || d.hookArgs != nil {
		t.Errorf("a Mac job got the Windows helper: %v", err)
	} else {
		stop()
	}
}

func TestOnlyACommandThatRanCounts(t *testing.T) {
	other := `{"type":"item.completed","item":{"type":"agent_message"}}` + "\n" + `{"type":"item.completed","item":{"type":"command_execution","status":"declined"}}`
	if ranCommand([]byte(other)) || !ranCommand([]byte(other+"\n"+`{"type":"item.completed","item":{"type":"command_execution","status":"failed"}}`)) {
		t.Error("miscounted the commands that ran")
	}
}
