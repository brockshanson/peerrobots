package gemini

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
	"github.com/peerrobots/peerrobots/internal/peer/sitepipe"
	"github.com/peerrobots/peerrobots/internal/peer/siteproxy"
)

var _ driver.SiteOpener = (*Driver)(nil)

func (d *Driver) OpenSites(sites []string) error {
	if tmpdirPlatform == "windows" && d.shellOff() {
		return errors.New("Gemini runs no commands here while web is on, so nothing would use them; drop web or the sites")
	}
	if !d.walled() && !d.agyLimit || d.plainJob {
		return errors.New("Gemini can be held to sites only with read: worktree")
	}
	d.sites = sites
	return nil
}

type agySandboxProxy struct {
	HTTP agyHTTPProxy `json:"http"`
}

type agyHTTPProxy struct {
	Address  string `json:"address"`
	CertFile string `json:"certFile"`
	Username string `json:"username"`
	Password string `json:"password"`
}

func writeUnusedCert(path string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	now := time.Now()
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "peer site proxy (unused)"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(48 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, key.Public(), key)
	if err != nil {
		return err
	}
	return os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
}

var certLists = []string{"/etc/ssl/certs/ca-certificates.crt", "/etc/pki/tls/certs/ca-bundle.crt", "/etc/ssl/ca-bundle.pem", "/etc/ssl/cert.pem"}

var proxyVars = []string{"HTTPS_PROXY", "https_proxy", "npm_config_https_proxy"}

var certVars = []string{"SSL_CERT_FILE", "CURL_CA_BUNDLE", "GIT_SSL_CAINFO", "PIP_CERT", "REQUESTS_CA_BUNDLE", "AWS_CA_BUNDLE", "NODE_EXTRA_CA_CERTS", "npm_config_cafile", "GRPC_DEFAULT_SSL_ROOTS_FILE_PATH"}

func (s *scopedHome) keepMachineCerts() error {
	i := slices.IndexFunc(certLists, func(p string) bool { _, err := os.Stat(p); return err == nil })
	if i < 0 {
		return errors.New("this machine's list of trusted certificates was not found")
	}
	list, err := os.ReadFile(certLists[i])
	if err != nil {
		return err
	}
	kept := filepath.Join(s.Root, "machine-certs.pem")
	if err := os.WriteFile(kept, list, 0o600); err != nil {
		return err
	}
	return s.startShellsWith(kept, certVars)
}

func (s *scopedHome) startShellsWith(value string, names []string) error {
	s.shellStart = filepath.Join(s.Root, "shell-start", ".zshenv")
	return errors.Join(os.MkdirAll(filepath.Dir(s.shellStart), 0o700),
		os.WriteFile(s.shellStart, []byte("export "+strings.Join(names, "="+shelltext.POSIX(value)+" ")+"="+shelltext.POSIX(value)+"\n"), 0o600))
}

func (d *Driver) openShellSites(sh *scopedHome) (func() error, error) {
	if len(d.sites) == 0 {
		return nil, nil
	}
	cert := filepath.Join(sh.Root, "site-proxy.pem")
	if err := writeUnusedCert(cert); err != nil {
		return nil, fmt.Errorf("gemini: make the site proxy's certificate: %w", err)
	}
	if err := sh.keepMachineCerts(); err != nil {
		return nil, fmt.Errorf("gemini: named sites: %w", err)
	}
	proxy, err := siteproxy.Start(siteproxy.Config{Hosts: d.sites, Log: siteproxy.PrintRefusals(d.cfg.Stderr, "a command gemini ran")})
	if err != nil {
		return nil, fmt.Errorf("gemini: %w", err)
	}
	user, password := proxy.Login()
	sh.shellProxy = &agySandboxProxy{HTTP: agyHTTPProxy{
		Address: "127.0.0.1:" + strconv.Itoa(proxy.Port()), CertFile: cert, Username: user, Password: password,
	}}
	if err := sh.writeSettings(); err != nil {
		_ = proxy.Close()
		return nil, err
	}
	return proxy.Close, nil
}

func (d *Driver) openHelper(ctx context.Context, sh *scopedHome, spawn *outerSpawn) error {
	if len(d.sites) == 0 || !d.agyLimit {
		return nil
	}
	root, log := sitepipe.Root(d.cfg.Getenv), d.siteLog
	if log == nil {
		log = siteproxy.PrintRefusals(d.cfg.Stderr, "a command gemini ran")
		if err := sitepipe.Check(ctx, d.cfg.Stderr, root, "agy "+*d.lastSeatIdentity.SHA256, d.scriptedTurn); err != nil {
			return fmt.Errorf("gemini: named sites: %w", err)
		}
	}
	helper, err := sitepipe.Open(sitepipe.Config{
		Sites: d.sites, Root: root, Log: log,
		Warn: func(what string) { fmt.Fprintln(d.cfg.Stderr, "peer: "+what) },
	})
	if err != nil {
		return fmt.Errorf("gemini: named sites: %w", err)
	}
	hooks, err := helper.AgyHooks()
	if err == nil {
		err = os.WriteFile(filepath.Join(sh.Root, filepath.FromSlash(hooksRelPath)), hooks, 0o600)
	}
	if err != nil {
		helper.Close()
		return fmt.Errorf("gemini: named sites: %w", err)
	}
	spawn.helper, spawn.stop = helper, func() error { helper.Close(); return nil }
	return nil
}

func (d *Driver) commandEnv(env []string, sh *scopedHome) []string {
	out := slices.Clone(env)
	if d.agyLimit {
		out = append(out, "npm_config_cache="+filepath.Join(sh.TmpDir, "npm"))
	}
	if d.agyLimit && jobplaces.RunsOwnScripts() {
		out = append(out, jobplaces.ScriptPolicy+"=Bypass")
	}
	return out
}

const standInToken = `{"token":{"access_token":"none","token_type":"Bearer","refresh_token":"none","expiry":"2099-01-01T00:00:00Z"},"auth_method":"consumer"}`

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
	stand.sites, stand.siteLog = []string{"listed.invalid"}, log
	stand.cfg.RealHome, stand.cfg.Stderr, stand.cfg.TelemetryEmitter, stand.cfg.ProviderPidCallback = home, io.Discard, nil, nil
	stand.cfg.BlobRoot, stand.cfg.SessionRoot, stand.cfg.Runner = filepath.Join(home, "blobs"), filepath.Join(home, "sessions"), scriptedRunner{d.cfg.Runner, model.URL}
	result, err := stand.Invoke(ctx, &driver.Engagement{EngagementID: "site-check", Workdir: &dir, OwnScratch: true}, "check")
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
	for _, kv := range env {
		if home, ok := strings.CutPrefix(kv, "HOME="); ok {
			for file, text := range map[string]string{oauthTokenRelPath: standInToken, ".gemini/antigravity-unified-session": ""} {
				path := filepath.Join(home, filepath.FromSlash(file))
				if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
					return nil, err
				}
			}
		}
	}
	env = append(slices.Clone(env), "CLOUD_CODE_URL="+r.url, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1", "HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9", "NO_PROXY=127.0.0.1")
	return r.Runner.Run(ctx, name, args, dir, env, stderr, tap, started)
}

func (d *Driver) recordMissedSites(result *envelope.Envelope, stdout []byte, helper *sitepipe.Job) {
	if helper == nil || result == nil {
		return
	}
	result.Warnings = append(result.Warnings, helper.Missed(ranCommand(stdout), d.sites,
		"agy runs hooks only while Google's server allows it, so try again later or use another agent.")...)
}

func ranCommand(stdout []byte) bool {
	for line := range bytes.Lines(stdout) {
		if f, ok := decodeStreamFrame(line); ok && f.StepUpdate != nil && f.StepUpdate.ToolName == "run_command" && f.StepUpdate.State == "DONE" {
			return true
		}
	}
	return false
}
