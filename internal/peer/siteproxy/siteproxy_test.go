package siteproxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type fixture struct {
	*Proxy
	mu     sync.Mutex
	events []Event
	dialed []string
}

func start(t *testing.T, addrs ...string) *fixture {
	t.Helper()
	echo, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = echo.Close() })
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(c, c); _ = c.Close() }()
		}
	}()
	f := &fixture{}
	f.Proxy, err = Start(Config{
		Hosts: []string{"api.example.com"},
		Log:   func(e Event) { f.mu.Lock(); f.events = append(f.events, e); f.mu.Unlock() },
		lookup: func(context.Context, string) ([]netip.Addr, error) {
			var out []netip.Addr
			for _, a := range addrs {
				out = append(out, netip.MustParseAddr(a))
			}
			if out == nil {
				return nil, errors.New("no such host")
			}
			return out, nil
		},
		dial: func(_ context.Context, a netip.AddrPort) (net.Conn, error) {
			f.mu.Lock()
			f.dialed = append(f.dialed, a.String())
			f.mu.Unlock()
			return net.Dial("tcp4", echo.Addr().String())
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func (f *fixture) request(t *testing.T, method, target, password string) (*http.Response, net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", f.Port()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	host := strings.TrimPrefix(target, "http://")
	fmt.Fprintf(c, "%s %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n", method, target, strings.TrimSuffix(host, "/"), base64.StdEncoding.EncodeToString([]byte("peer:"+password)))
	r := bufio.NewReader(c)
	res, err := http.ReadResponse(r, &http.Request{Method: method})
	if err != nil {
		t.Fatal(err)
	}
	return res, c, r
}

func TestAllowedSiteGetsATunnel(t *testing.T) {
	f := start(t, "1.1.1.1")
	res, c, r := f.request(t, "CONNECT", "API.example.com:443", f.password)
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	fmt.Fprint(c, "through")
	_ = c.(*net.TCPConn).CloseWrite()
	if got, err := io.ReadAll(r); err != nil || string(got) != "through" {
		t.Fatalf("%q, %v", got, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.dialed) != 1 || f.dialed[0] != "1.1.1.1:443" || len(f.events) != 1 || !f.events[0].Allowed {
		t.Fatalf("dialed %v, events %+v", f.dialed, f.events)
	}
}

func TestEverythingElseIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, method, target, password string
		addrs                          []string
		status                         int
	}{
		{"other site", "CONNECT", "example.com:443", "", []string{"1.1.1.1"}, 403},
		{"subdomain", "CONNECT", "x.api.example.com:443", "", []string{"1.1.1.1"}, 403},
		{"trailing dot", "CONNECT", "api.example.com.:443", "", []string{"1.1.1.1"}, 403},
		{"address", "CONNECT", "1.1.1.1:443", "", []string{"1.1.1.1"}, 403},
		{"other port", "CONNECT", "api.example.com:22", "", []string{"1.1.1.1"}, 403},
		{"plain HTTP", "GET", "http://api.example.com/", "", []string{"1.1.1.1"}, 403},
		{"wrong password", "CONNECT", "api.example.com:443", "guess", []string{"1.1.1.1"}, 407},
		{"private", "CONNECT", "api.example.com:443", "", []string{"fd00::"}, 502},
		{"one of two private", "CONNECT", "api.example.com:443", "", []string{"1.1.1.1", "127.0.0.1"}, 502},
		{"no address", "CONNECT", "api.example.com:443", "", nil, 502},
	} {
		f := start(t, tc.addrs...)
		if tc.password == "" {
			tc.password = f.password
		}
		res, _, _ := f.request(t, tc.method, tc.target, tc.password)
		f.mu.Lock()
		if res.StatusCode != tc.status || len(f.dialed) != 0 || len(f.events) != 1 || f.events[0].Allowed || f.events[0].Reason == "" {
			t.Errorf("%s: status %d, dialed %v, events %+v", tc.name, res.StatusCode, f.dialed, f.events)
		}
		f.mu.Unlock()
	}
}

func TestPublicAddresses(t *testing.T) {
	for _, a := range []string{"127.0.0.1", "169.254.169.254", "100.64.0.0", "0.0.0.0", "224.0.0.1", "240.0.0.0", "198.18.0.0", "192.0.0.0", "192.88.99.0",
		"::1", "::", "fe80::1", "fd00::", "ff02::1", "::ffff:127.0.0.1", "::127.0.0.1", "64:ff9b::", "2002:7f00:1::"} {
		if public(netip.MustParseAddr(a)) {
			t.Errorf("%s counts as public", a)
		}
	}
	for _, a := range []string{"1.1.1.1", "2620::", "::ffff:1.1.1.1"} {
		if !public(netip.MustParseAddr(a)) {
			t.Errorf("%s does not count as public", a)
		}
	}
}

func TestCloseCutsOpenTunnels(t *testing.T) {
	f := start(t, "1.1.1.1")
	_, _, r := f.request(t, "CONNECT", "api.example.com:443", f.password)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadByte(); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the tunnel outlived the proxy: %v", err)
	}
	if c, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", f.Port())); err == nil {
		_ = c.Close()
		t.Fatal("still listening")
	}
}

func TestStartNeedsExactNamesAndMakesItsOwnPassword(t *testing.T) {
	for _, hosts := range [][]string{nil, {"*.example.com"}, {"Example.com"}, {"localhost"}, {"1.1.1.1"}, {"a.b:443"}, {""}, {"a..b"}} {
		if p, err := Start(Config{Hosts: hosts}); err == nil {
			_ = p.Close()
			t.Errorf("accepted %q", hosts)
		}
	}
	a, b := start(t, "1.1.1.1"), start(t, "1.1.1.1")
	u, err := url.Parse(a.URL())
	if err != nil {
		t.Fatal(err)
	}
	if pw, _ := u.User.Password(); pw != a.password || len(pw) < 40 || a.password == b.password || u.Hostname() != "127.0.0.1" {
		t.Fatalf("url %v", u.Redacted())
	}
}

func TestAHalfFinishedTunnelLetsGoOfItsSlot(t *testing.T) {
	silent, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = silent.Close() })
	f := start(t, "1.1.1.1")
	f.cfg.halfOpen = 50 * time.Millisecond
	f.cfg.dial = func(context.Context, netip.AddrPort) (net.Conn, error) {
		return net.Dial("tcp4", silent.Addr().String())
	}
	_, c, r := f.request(t, "CONNECT", "api.example.com:443", f.password)
	_ = c.(*net.TCPConn).CloseWrite()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := r.ReadByte(); !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
		t.Fatalf("the tunnel stayed open: %v", err)
	}
}

func TestAServerInsidePeerNeedsThePasswordToo(t *testing.T) {
	served := 0
	p, err := Start(Config{Inside: map[string]http.Handler{"inside.invalid": http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { served++; w.WriteHeader(http.StatusTeapot) })}})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{Proxy: p}
	defer func() { _ = f.Close() }()
	for _, tc := range []struct {
		method, target, password string
		status                   int
	}{
		{"GET", "http://inside.invalid/", f.password, 418}, {"GET", "http://inside.invalid/", "guess", 407},
		{"GET", "http://other.invalid/", f.password, 403}, {"CONNECT", "inside.invalid:443", f.password, 403},
	} {
		if res, _, _ := f.request(t, tc.method, tc.target, tc.password); res.StatusCode != tc.status {
			t.Errorf("%+v: %d", tc, res.StatusCode)
		}
	}
	if served != 1 {
		t.Errorf("served %d", served)
	}
}
