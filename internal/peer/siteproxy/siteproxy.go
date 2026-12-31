// Package siteproxy is the only way out of a fenced job: a local proxy that
// connects to a fixed list of hosts and refuses everything else.
package siteproxy

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Event is one decision. It never holds anything sent through the proxy.
type Event struct {
	Host    string
	Allowed bool
	// Reason says why a request was refused.
	Reason string
}

type Config struct {
	// Hosts are exact names. A subdomain of a listed host is not listed.
	Hosts  []string
	Inside map[string]http.Handler
	// Log receives every decision; calls do not overlap.
	Log      func(Event)
	Listener net.Listener
	Prepare  func(ctx context.Context, host, address string)

	lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	dial   func(ctx context.Context, addr netip.AddrPort) (net.Conn, error)
	nearby func() ([]net.Addr, error)

	halfOpen time.Duration
}

// Proxy serves one job until Close.
type Proxy struct {
	cfg      Config
	password string
	listener net.Listener
	server   *http.Server

	mu     sync.Mutex
	closed bool
	open   map[net.Conn]struct{}
	logMu  sync.Mutex

	prepared map[string]*sync.Once
}

const (
	setupTimeout   = 20 * time.Second
	maxConnections = 128
	maxAddrs       = 16
	dialStagger    = 200 * time.Millisecond
)

// Start listens on a free loopback port with a password made for this job.
func Start(cfg Config) (*Proxy, error) {
	if len(cfg.Hosts)+len(cfg.Inside) == 0 {
		return nil, errors.New("site proxy: no hosts to allow")
	}
	for _, h := range cfg.Hosts {
		if !ValidHost(h) {
			return nil, fmt.Errorf("site proxy: %q is not a lower-case host name", h)
		}
	}
	if cfg.lookup == nil {
		cfg.lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	if cfg.dial == nil {
		cfg.dial = func(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", addr.String())
		}
	}
	if cfg.halfOpen == 0 {
		cfg.halfOpen = 5 * time.Minute
	}
	if cfg.nearby == nil {
		cfg.nearby = net.InterfaceAddrs
	}
	secret := make([]byte, 24)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("site proxy: make a password: %w", err)
	}
	l := cfg.Listener
	if l == nil {
		var err error
		if l, err = net.Listen("tcp4", "127.0.0.1:0"); err != nil {
			return nil, fmt.Errorf("site proxy: listen: %w", err)
		}
	}
	p := &Proxy{cfg: cfg, password: hex.EncodeToString(secret), listener: l, open: map[net.Conn]struct{}{}, prepared: map[string]*sync.Once{}}
	for _, h := range cfg.Hosts {
		p.prepared[h] = new(sync.Once)
	}
	p.server = &http.Server{Handler: http.HandlerFunc(p.serve), ReadHeaderTimeout: setupTimeout,
		ReadTimeout: 2 * setupTimeout, WriteTimeout: 3 * setupTimeout, IdleTimeout: setupTimeout, MaxHeaderBytes: 16 << 10}
	go func() { _ = p.server.Serve(newCappedListener(l, maxConnections)) }()
	return p, nil
}

func PrintRefusals(w io.Writer, seat string, quiet ...string) func(Event) {
	seen := map[string]bool{}
	for _, host := range quiet {
		seen[host] = true
	}
	return func(e Event) {
		if !e.Allowed && !seen[e.Host] {
			seen[e.Host] = true
			fmt.Fprintf(w, "peer: %s asked for %s and was refused: %s\n", seat, e.Host, e.Reason)
		}
	}
}

func (p *Proxy) Port() int { return p.listener.Addr().(*net.TCPAddr).Port }

func (p *Proxy) Login() (name, password string) { return "peer", p.password }

// URL is the proxy address with its password, for HTTPS_PROXY.
func (p *Proxy) URL() string {
	return (&url.URL{Scheme: "http", User: url.UserPassword("peer", p.password), Host: p.listener.Addr().String()}).String()
}

// Close stops the proxy and cuts every open connection.
func (p *Proxy) Close() error {
	p.mu.Lock()
	p.closed = true
	for c := range p.open {
		_ = c.Close()
	}
	p.mu.Unlock()
	return p.server.Close()
}

func (p *Proxy) serve(w http.ResponseWriter, r *http.Request) {
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("peer:"+p.password))
	if p.cfg.Listener == nil && subtle.ConstantTimeCompare([]byte(r.Header.Get("Proxy-Authorization")), []byte(want)) != 1 {
		w.Header().Set("Proxy-Authenticate", `Basic realm="peer"`)
		p.refuse(w, r, http.StatusProxyAuthRequired, "no password for this job")
		return
	}
	if inside := p.cfg.Inside[r.URL.Host]; inside != nil && r.Method != http.MethodConnect {
		limits := http.NewResponseController(w)
		_ = limits.SetReadDeadline(time.Time{})
		_ = limits.SetWriteDeadline(time.Time{})
		inside.ServeHTTP(w, r)
		return
	}
	if r.Method != http.MethodConnect {
		p.refuse(w, r, http.StatusForbidden, "only HTTPS is allowed")
		return
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || port != "443" {
		p.refuse(w, r, http.StatusForbidden, "only port 443 is allowed")
		return
	}
	host = strings.ToLower(host)
	if !slices.Contains(p.cfg.Hosts, host) {
		p.refuse(w, r, http.StatusForbidden, "not an allowed site")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), setupTimeout)
	defer cancel()
	upstream, err := p.connect(ctx, host)
	if err != nil {
		p.refuse(w, r, http.StatusBadGateway, err.Error())
		return
	}
	defer func() { _ = upstream.Close() }()
	if address, _, err := net.SplitHostPort(upstream.RemoteAddr().String()); err == nil && p.cfg.Prepare != nil {
		p.prepared[host].Do(func() { p.cfg.Prepare(ctx, host, address) })
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		p.refuse(w, r, http.StatusInternalServerError, "connection cannot be taken over")
		return
	}
	client, buffered, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer func() { _ = client.Close() }()
	if !p.track(client, upstream) {
		return
	}
	defer p.forget(client, upstream)
	p.log(Event{Host: host, Allowed: true})
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { pipe(upstream, buffered); done <- struct{}{} }()
	go func() { pipe(client, upstream); done <- struct{}{} }()
	<-done
	select {
	case <-done:
	case <-time.After(p.cfg.halfOpen):
	}
}

// connect dials the address it checked: a second lookup could answer differently.
func (p *Proxy) connect(ctx context.Context, host string) (net.Conn, error) {
	addrs, err := p.cfg.lookup(ctx, host)
	if err != nil {
		return nil, errors.New("the site's address could not be found")
	}
	nearby, err := p.cfg.nearby()
	if err != nil {
		return nil, errors.New("this machine's own networks could not be listed")
	}
	for _, a := range addrs {
		if !public(a) {
			return nil, errors.New("the site's address is not a public one")
		}
		if onNetwork(nearby, a) {
			return nil, errors.New("the site's address is on this machine's own network")
		}
	}
	if c := p.dialFirst(ctx, addrs[:min(len(addrs), maxAddrs)]); c != nil {
		return c, nil
	}
	return nil, errors.New("the site did not answer")
}

func (p *Proxy) dialFirst(ctx context.Context, addrs []netip.Addr) net.Conn {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	answers := make(chan net.Conn)
	for i, a := range addrs {
		go func() {
			var c net.Conn
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(i) * dialStagger):
				c, _ = p.cfg.dial(ctx, netip.AddrPortFrom(a.Unmap(), 443))
			}
			select {
			case answers <- c:
			case <-ctx.Done():
				if c != nil {
					_ = c.Close()
				}
			}
		}()
	}
	for range addrs {
		select {
		case c := <-answers:
			if c != nil {
				return c
			}
		case <-ctx.Done():
			return nil
		}
	}
	return nil
}

func pipe(dst net.Conn, src io.Reader) {
	_, err := io.Copy(dst, src)
	if half, ok := dst.(interface{ CloseWrite() error }); ok && err == nil {
		_ = half.CloseWrite()
		return
	}
	_ = dst.Close()
}

func (p *Proxy) track(conns ...net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	for _, c := range conns {
		p.open[c] = struct{}{}
	}
	return true
}

func (p *Proxy) forget(conns ...net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range conns {
		delete(p.open, c)
	}
}

func (p *Proxy) refuse(w http.ResponseWriter, r *http.Request, status int, reason string) {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if !ValidHost(strings.ToLower(host)) {
		host = "(not a host name)"
	}
	p.log(Event{Host: strings.ToLower(host), Reason: reason})
	http.Error(w, "peer: "+reason, status)
}

func (p *Proxy) log(e Event) {
	if p.cfg.Log == nil {
		return
	}
	p.logMu.Lock()
	defer p.logMu.Unlock()
	p.cfg.Log(e)
}

// ValidHost reports whether h is an exact lower-case site name.
func ValidHost(h string) bool {
	if len(h) == 0 || len(h) > 253 || !strings.Contains(h, ".") {
		return false
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" || label[0] == '-' {
			return false
		}
	}
	return true
}

// Go's own checks miss these; some IPv6 forms carry an IPv4 address.
var notPublic = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"::/96", "::ffff:0:0:0/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20", "5f00::/16", "fec0::/10",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

func public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.Zone() != "" || !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	return !slices.ContainsFunc(notPublic, func(p netip.Prefix) bool { return p.Contains(a) })
}
