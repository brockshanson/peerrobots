//go:build darwin || linux

package copilot

import (
	"bytes"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

var status502 = regexp.MustCompile(`\b502\b`)

func TestHireCommandsReachOnlyNamedSites(t *testing.T) {
	l := newJobLab(t)
	var stderr bytes.Buffer
	l.d.cfg.Stderr = &stderr
	if !l.d.LimitJobReads() {
		t.Skip("Copilot's sandbox does not start here")
	}
	if err := l.d.OpenSites([]string{"named.example.invalid"}); err != nil {
		t.Skip(err)
	}
	curl := func(site string) string {
		return "curl -sm9 -o /dev/null -w '%{http_connect}' https://" + site + "/x; echo \" rc $?\""
	}
	named, other := "named.example.invalid", "other.example.invalid"
	calls := []scriptedCall{
		commandCall(curl(named)), commandCall("curl -fsSL https://" + named + "/x | head -5; echo ran"),
		commandCall("git ls-remote https://" + named + "/r.git"), commandCall("npm view x --registry=https://" + named + "/ --fetch-retries=0"),
		commandCall("curl -sm9 -o /dev/null -w '%{http_connect}' https://" + named + "/x; printf ' rc %s\\n' $?"),
		commandCall(curl(other)), commandCall("u=https://" + other + "; curl -sm9 -o /dev/null -w '%{http_connect}' $u"), commandCall(curl("sub." + named)),
		commandCall("git ls-remote https://" + other + "/r.git"), commandCall("npm view x --registry=https://" + other + "/ --fetch-retries=0"),
		commandCall("curl --noproxy '*' -sm3 -o /dev/null $(cat url); echo direct $?"),
	}
	if _, err := exec.LookPath("wget"); err == nil {
		calls = append(calls, commandCall("wget -q -T9 -t1 -O- https://"+named+"/x; echo wget $?"))
	}
	l.put(l.work+"/url", l.server.URL+"/x")
	var next *driver.EngagementContinuation
	for turn := 1; turn <= 2; turn++ {
		stderr.Reset()
		env, out := l.turn(turn, next, calls...)
		next = &driver.EngagementContinuation{Kind: env.Continuation.Kind, ID: env.Continuation.ID}
		if len(out) != len(calls) {
			t.Fatalf("turn %d: %d outputs", turn, len(out))
		}
		for i, text := range out {
			t.Logf("turn %d call %d: %.300s", turn, i, text)
			reached := status502.MatchString(text) // a temporary folder's name can hold 502 too
			if i < 11 && i < 5 != reached {
				t.Errorf("turn %d call %d: reached the named site's address lookup %v", turn, i, reached)
			}
		}
		if !strings.Contains(stderr.String(), named+" and was refused: the site's address could not be found") {
			t.Errorf("turn %d: peer's proxy let nothing through to %s: %s", turn, named, stderr.String())
		}
		if len(calls) > 11 && !strings.Contains(out[11], "wget ") {
			t.Errorf("turn %d: wget was refused before it started: %s", turn, out[11])
		}
		if strings.Contains(out[10], "direct 0") || !strings.Contains(out[10], "direct ") {
			t.Errorf("turn %d: a command went around the proxy: %s", turn, out[10])
		}
	}
}
