package siteproxy

import (
	"bufio"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func (f *fixture) raw(t *testing.T, text string) (statuses []string) {
	t.Helper()
	c, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", f.Port()))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(700 * time.Millisecond))
	auth := "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("peer:"+f.password))
	_, _ = io.WriteString(c, strings.ReplaceAll(strings.ReplaceAll(text, "AUTH", auth), "\n", "\r\n"))
	for s := bufio.NewScanner(c); s.Scan(); {
		if strings.HasPrefix(s.Text(), "HTTP/1.1 ") {
			statuses = append(statuses, s.Text())
		}
	}
	return statuses
}

func TestPromiseOnlyTheListedNameOn443(t *testing.T) {
	const h = "api.example.com"
	for _, target := range []string{
		h + ".:443", h + ":0443", h + ":+443", h + ":https", h + ":65979", h + ":443:443", "[" + h + "]:443", h + "%00:443", h + "%25x:443",
		"x@evil.example:443", h + "@127.0.0.1:443", "127.0.0.1:443", "2130706433:443", "0x7f.1:443", "0177.0.0.1:443", "[::1]:443", "[::ffff:127.0.0.1]:443",
		"[fe80::1%25lo]:443", "*.example.com:443", "\u0430pi.example.com:443", h + "/:443", h + "#:443", h, "http://" + h + ":443/",
	} {
		f := start(t, "1.1.1.1")
		got := f.raw(t, "CONNECT "+target+" HTTP/1.1\nHost: "+h+":443\nAUTH\n\n")
		if len(f.dialed) != 0 || len(got) > 0 && strings.Contains(got[0], " 200 ") {
			t.Errorf("%q: %q dialed %v", target, got, f.dialed)
		}
	}
	for _, target := range []string{h + ":443", "API.Example.COM:443"} {
		f := start(t, "1.1.1.1")
		got := f.raw(t, "CONNECT "+target+" HTTP/1.1\nHost: evil.example:22\nAUTH\n\n")
		if len(got) != 1 || !strings.Contains(got[0], " 200 ") || fmt.Sprint(f.dialed) != "[1.1.1.1:443]" {
			t.Errorf("control %q: %q dialed %v", target, got, f.dialed)
		}
	}
	f := start(t, "1.1.1.1")
	got := f.raw(t, "GET http://127.0.0.1:1/ HTTP/1.1\nHost: "+h+"\nAUTH\n\nCONNECT evil.example:443 HTTP/1.1\nHost: "+h+":443\nAUTH\n\nCONNECT "+h+":443 HTTP/1.1\nHost: x\n\n")
	if len(f.dialed) != 0 || strings.Contains(fmt.Sprint(got), " 200 ") {
		t.Errorf("kept connection: %q dialed %v", got, f.dialed)
	}
	t.Logf("kept connection: %q", got)
}

func TestPromiseNoAddressFormHidesAPrivateOne(t *testing.T) {
	for _, a := range []string{"::ffff:169.254.169.254", "fe80::1%lo"} {
		if public(netip.MustParseAddr(a)) {
			t.Errorf("%s counts as public", a)
		}
	}
	for name, digits := range map[string]string{
		"NAT64":               "0064ff9b0000000000000000a9fea9fe",
		"local NAT64":         "0064ff9b0001000000000000a9fea9fe",
		"6to4":                "2002a9fea9fe00000000000000000001",
		"Teredo":              "20010000a9fea9fe0000000000000000",
		"site-local":          "fec00000000000000000000000000001",
		"private A":           "00000000000000000000ffff0a000001",
		"private B":           "00000000000000000000ffffac100001",
		"private C":           "00000000000000000000ffffc0a80001",
		"broadcast":           "00000000000000000000ffffffffffff",
		"cloud metadata":      "fd000ec2000000000000000000000254",
		"translated loopback": "0000000000000000ffff00007f000001",
		"documentation":       "3fff0000000000000000000000000001",
		"segment routing":     "5f000000000000000000000000000001",
	} {
		raw, err := hex.DecodeString(digits)
		if a, ok := netip.AddrFromSlice(raw); err != nil || !ok || public(a) {
			t.Errorf("%s (%s) counts as public: %v", name, a, err)
		}
	}
}
