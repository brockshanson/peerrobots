package siteproxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func interfaces(t *testing.T, cidrs ...string) []net.Addr {
	t.Helper()
	var out []net.Addr
	for _, s := range cidrs {
		ip, network, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		network.IP = ip
		out = append(out, network)
	}
	return out
}

func TestThisMachinesOwnNetworksAreRefused(t *testing.T) {
	for _, tc := range []struct {
		own, site string
		want      int
	}{
		{"1.1.1.1/32", "1.1.1.1", 502}, {"1.1.1.1/0", "1.1.1.1", 502}, {"1.7.4.4/13", "1.1.1.1", 502}, {"1.7.4.4/13", "::ffff:1.1.1.1", 502},
		{"2600::/10", "2620::", 502}, {"1.7.4.4/24", "1.1.1.1", 200}, {"1.7.4.4/0", "1.1.1.1", 200}, {"2600::/64", "2620::", 200},
	} {
		f := start(t, tc.site)
		f.cfg.nearby = func() ([]net.Addr, error) { return interfaces(t, "127.0.0.1/8", tc.own), nil }
		if res, _, _ := f.request(t, http.MethodConnect, "api.example.com:443", f.password); res.StatusCode != tc.want || (tc.want == 502) != (len(f.dialed) == 0) {
			t.Errorf("%+v: status %d dialed %v", tc, res.StatusCode, f.dialed)
		}
	}
	f := start(t, "1.1.1.1")
	f.cfg.nearby = func() ([]net.Addr, error) { return nil, errors.New("no interfaces") }
	if res, _, _ := f.request(t, http.MethodConnect, "api.example.com:443", f.password); res.StatusCode != 502 || len(f.dialed) != 0 {
		t.Errorf("unknown networks: status %d dialed %v", res.StatusCode, f.dialed)
	}
	f = start(t, "1.1.1.1")
	if addrs, err := f.cfg.nearby(); err != nil || len(addrs) == 0 {
		t.Errorf("the real interfaces: %v %v", addrs, err)
	}
}

func TestUnfinishedConnectionsAreCapped(t *testing.T) {
	f := start(t, "1.1.1.1")
	addr := f.listener.Addr().String()
	var held []net.Conn
	for range maxConnections {
		c, err := net.Dial("tcp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		_, _ = io.WriteString(c, "CONNECT api")
		held = append(held, c)
	}
	answered := func() bool {
		c, err := net.Dial("tcp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.WriteString(c, "GET http://api.example.com/ HTTP/1.1\r\nHost: api.example.com\r\n\r\n")
		line, _ := bufio.NewReader(c).ReadString('\n')
		return strings.HasPrefix(line, "HTTP/1.1 407")
	}
	if answered() {
		t.Fatalf("connection %d was served", maxConnections+1)
	}
	_ = held[0].Close()
	for deadline := time.Now().Add(5 * time.Second); !answered(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a closed connection kept its slot")
		}
	}
	if s := f.server; s.ReadHeaderTimeout <= 0 || s.ReadTimeout <= 0 || s.WriteTimeout <= 0 || s.IdleTimeout <= 0 {
		t.Errorf("a connection that never finishes is kept: %+v", s)
	}
}

func TestASilentAddressDoesNotHoldUpTheOthers(t *testing.T) {
	f := start(t, "2620::", "1.1.1.1")
	dial := f.cfg.dial
	f.cfg.dial = func(ctx context.Context, a netip.AddrPort) (net.Conn, error) {
		if a.Addr().Is6() {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return dial(ctx, a)
	}
	began := time.Now()
	if res, _, _ := f.request(t, http.MethodConnect, "api.example.com:443", f.password); res.StatusCode != 200 || time.Since(began) > 5*time.Second {
		t.Errorf("status %d after %s", res.StatusCode, time.Since(began))
	}
}
