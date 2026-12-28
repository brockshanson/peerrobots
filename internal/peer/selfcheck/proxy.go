package selfcheck

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"slices"
	"time"
)

func Proxy(next http.Handler, hosts ...string) (http.Handler, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), DNSNames: hosts, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	raw, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	config := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{raw}, PrivateKey: key}}}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			next.ServeHTTP(w, r)
			return
		}
		host, _, _ := net.SplitHostPort(r.Host)
		hijacker, ok := w.(http.Hijacker)
		if !ok || !slices.Contains(hosts, host) {
			http.Error(w, "not answered here", http.StatusBadGateway)
			return
		}
		conn, _, err := hijacker.Hijack()
		if err != nil {
			return
		}
		if _, err := conn.Write([]byte("HTTP/1.1 200 OK\r\n\r\n")); err != nil {
			_ = conn.Close()
			return
		}
		done := make(chan net.Conn, 1)
		done <- tls.Server(conn, config)
		srv := &http.Server{Handler: next, ReadHeaderTimeout: 10 * time.Second}
		_ = srv.Serve(&oneConn{done, conn.LocalAddr()})
	})
	return handler, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}), nil
}

type oneConn struct {
	next chan net.Conn
	addr net.Addr
}

func (o *oneConn) Accept() (net.Conn, error) {
	select {
	case conn := <-o.next:
		return conn, nil
	default:
		return nil, net.ErrClosed
	}
}

func (o *oneConn) Close() error   { return nil }
func (o *oneConn) Addr() net.Addr { return o.addr }
