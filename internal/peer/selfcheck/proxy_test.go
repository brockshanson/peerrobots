package selfcheck

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestTheProxyAnswersOnlyTheNamedSite(t *testing.T) {
	handler, cert, err := Proxy(Google{}.Serve(NewModel(Google{})), "known.example")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	at, _ := url.Parse(server.URL)
	trusted := x509.NewCertPool()
	if !trusted.AppendCertsFromPEM(cert) {
		t.Fatal("no certificate")
	}
	get := func(from string, roots *x509.CertPool) (string, error) {
		transport := &http.Transport{Proxy: http.ProxyURL(at), TLSClientConfig: &tls.Config{RootCAs: roots}}
		defer transport.CloseIdleConnections()
		r, err := (&http.Client{Transport: transport}).Get(from)
		if err != nil {
			return "", err
		}
		defer func() { _ = r.Body.Close() }()
		text, err := io.ReadAll(r.Body)
		return string(text), err
	}
	if got, err := get("https://known.example/oauth2/v2/userinfo", trusted); err != nil || !strings.Contains(got, "check@example.com") {
		t.Errorf("the named site: %q %v", got, err)
	}
	if got, err := get("https://other.example/", trusted); err == nil || !strings.Contains(err.Error(), "Bad Gateway") {
		t.Errorf("another site: %q %v", got, err)
	}
	if got, err := get("https://known.example/", x509.NewCertPool()); err == nil {
		t.Errorf("without the certificate: %q", got)
	}
}
