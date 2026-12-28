package driver

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func TestArchiveFailureLogRedactsCredentialShapesBeforeBlobWrite(t *testing.T) {
	const githubToken = "ghp_0123456789abcdefghijklmnopqrstuvwxyzABCD"
	const openAIToken = "sk-0123456789abcdefghijklmnop"
	const assignedSecret = "opaque-provider-session-secret"
	const jsonAssignedSecret = "opaque-json-provider-session-secret"
	const googleAccessToken = "ya29.a0AfH6SMAExampleGoogleAccessToken"
	const googleRefreshToken = "1/" + "/0gExampleGoogleRefreshToken"
	const jwt = "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJwZWVyIn0.signature"
	const githubPAT = "github_pat_0123456789abcdefghijklmnopqrstuvwxyz"
	const googleAPIKey = "AIza0123456789abcdefghijklmnopqrstuvwxy"
	const googleClientSecret = "GOCSPX-opaqueGoogleClientSecret"
	const bearerSignature = "tid=tenant;exp=9999999999;nonce=opaque:signature"
	const bearerSignatureTail = "signature"
	env := &envelope.Envelope{
		Status: envelope.StatusError,
		Error:  &envelope.Error{Code: "seat_unavailable", Message: "authentication failed: token=" + githubToken},
	}

	ArchiveFailureLog(t.TempDir(), env, []byte("authorization: Bearer "+githubToken+"\nAuthorization: Bearer "+bearerSignature+"\napi_key="+openAIToken+"\nGEMINI_API_KEY="+googleAPIKey+"\nGOOGLE_API_KEY="+googleAPIKey+"\nclient_secret="+googleClientSecret+"\ngithub_token="+assignedSecret+"\noauth_token="+assignedSecret+"\nsessionToken="+assignedSecret+"\nsecret="+assignedSecret+"\n{\"access_token\":\""+googleAccessToken+"\",\"refresh_token\": \""+googleRefreshToken+"\",\"id_token\":\""+jwt+"\",\"token\":\""+githubPAT+"\",\"secret\":\""+jsonAssignedSecret+"\"}\n{\\\"access_token\\\":\\\""+assignedSecret+"\\\"}\nstandalone "+googleAccessToken+" "+googleRefreshToken+" "+jwt+" "+githubPAT+" "+googleAPIKey+"\n"))
	if env.VendorLog == nil {
		t.Fatal("failed turn did not retain a vendor log")
	}
	stored, err := os.ReadFile(env.VendorLog.BlobPath)
	if err != nil {
		t.Fatalf("read retained vendor log: %v", err)
	}
	for _, secret := range []string{githubToken, openAIToken, assignedSecret, jsonAssignedSecret, googleAccessToken, googleRefreshToken, jwt, githubPAT, googleAPIKey, googleClientSecret, bearerSignature, bearerSignatureTail} {
		if strings.Contains(string(stored), secret) || strings.Contains(env.Error.Message, secret) {
			t.Fatalf("credential-shaped value %q survived redaction: log=%q error=%q", secret, stored, env.Error.Message)
		}
	}
	if !strings.Contains(string(stored), "[REDACTED]") || !strings.Contains(env.Error.Message, "[REDACTED]") {
		t.Fatalf("redaction marker missing: log=%q error=%q", stored, env.Error.Message)
	}
}

func TestRedactVendorLogTakesTheWholeQuotedValue(t *testing.T) {
	for in, want := range map[string]string{
		`password="alpha,bravo;charlie} delta] echo" next`:     `password=[REDACTED] next`,
		`password='alpha, bravo' next`:                         `password=[REDACTED] next`,
		`{"password": "al\"pha,bravo", "id": "7"}`:             `{"password=[REDACTED], "id": "7"}`,
		`{\"password\":\"al\\\"pha,bravo\",\"id\":\"7\"}`:      `{\"password=[REDACTED],\"id\":\"7\"}`,
		"password=\"alpha, bravo\nnext line":                   "password=[REDACTED]\nnext line",
		"{\\\"password\\\":\\\"alpha, bravo\nnext line":        "{\\\"password=[REDACTED]\nnext line",
		`password="al"pha"bravo, next`:                         `password=[REDACTED]`,
		`password="alpha password="bravo" next`:                `password=[REDACTED]`,
		`password=alpha, next`:                                 `password=[REDACTED], next`,
		`password="al pha stderr: password="al pha` + "\nnext": "password=[REDACTED]\nnext",
		`password=" al pha stderr: password=" al pha`:          `password=[REDACTED]`,
		`{"password": "al pha: {"password": "al pha`:           `{"password=[REDACTED]`,
		`password='al pha's bravo' next`:                       `password=[REDACTED]`,
		`password="alpha". Next "step"`:                        `password=[REDACTED] Next "step"`,
		`password=al,pha;bravo}charlie, next`:                  `password=[REDACTED], next`,
		`{"token":7,"id":"8"}`:                                 `{"token=[REDACTED],"id":"8"}`,
		`Authorization: Basic dXNlcjpwYXNz next`:               `Authorization=[REDACTED] next`,
		`{"Authorization":"Basic dXNlcjpwYXNz","id":"8"}`:      `{"Authorization=[REDACTED],"id":"8"}`,
		`token: 401 Unauthorized, retry "later"`:               `token=[REDACTED] Unauthorized, retry "later"`,
	} {
		if got := string(RedactVendorLog([]byte(in))); got != want {
			t.Errorf("RedactVendorLog(%s)\n got %s\nwant %s", in, got, want)
		}
	}
}

func TestIdentityForExecutableHashesResolvedBinaryAndLeavesShimsUnavailable(t *testing.T) {
	dir := t.TempDir()
	fixtureName := "fixture-seat"
	if runtime.GOOS == "windows" {
		fixtureName += ".exe"
	}
	binary := filepath.Join(dir, fixtureName)
	data := []byte("\x7fELFfixture native executable bytes\n")
	if err := os.WriteFile(binary, data, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	identity := IdentityForExecutable("fixture-seat", "1.2.3", "fixture", TierProcess)
	wantSum := sha256.Sum256(data)
	want := hex.EncodeToString(wantSum[:])
	if identity.SHA256 == nil || *identity.SHA256 != want || identity.Version == nil || *identity.Version != "1.2.3" {
		t.Fatalf("resolved executable identity = %+v, want sha=%s version=1.2.3", identity, want)
	}
	if missing := IdentityForExecutable(filepath.Join(dir, "missing"), "", "fixture", TierProcess); missing.SHA256 != nil {
		t.Fatalf("missing executable acquired a digest: %+v", missing)
	}
	shim := filepath.Join(dir, "copilot")
	if err := os.WriteFile(shim, []byte("#!/usr/bin/env node\nconsole.log('shim')\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if shimIdentity := IdentityForExecutable(shim, "", "fixture", TierProcess); shimIdentity.SHA256 != nil {
		t.Fatalf("node shim acquired an authoritative digest: %+v", shimIdentity)
	}
	shellShim := filepath.Join(dir, "shell-wrapper")
	if err := os.WriteFile(shellShim, []byte("#!/bin/sh\nexec fixture-seat \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if shimIdentity := IdentityForExecutable(shellShim, "", "fixture", TierProcess); shimIdentity.SHA256 != nil {
		t.Fatalf("shell shim acquired an authoritative digest: %+v", shimIdentity)
	}
	nonNative := filepath.Join(dir, "opaque-launcher")
	if err := os.WriteFile(nonNative, []byte("opaque package-manager launcher"), 0o755); err != nil {
		t.Fatal(err)
	}
	if nonNativeIdentity := IdentityForExecutable(nonNative, "", "fixture", TierProcess); nonNativeIdentity.SHA256 != nil {
		t.Fatalf("non-native launcher acquired an authoritative digest: %+v", nonNativeIdentity)
	}
	shellFile, err := os.Open(shellShim)
	if err != nil {
		t.Fatal(err)
	}
	defer shellFile.Close()
	if !isCredentialShim(shellShim, shellFile) {
		t.Fatal("#!/bin/sh wrapper was not classified as a shim")
	}
	stray := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(stray, []byte("\x7fELFstray executable"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(filepath.Dir(stray)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	t.Setenv("PATH", dir)
	if bare := IdentityForExecutable("claude", "", "fixture", TierProcess); bare.SHA256 != nil {
		t.Fatalf("unresolved bare name hashed a stray working-directory file: %+v", bare)
	}
}

func TestAuthSourceFromEnvReportsTheExactSpawnCredentialChannel(t *testing.T) {
	if got := AuthSourceFromEnv([]string{"OPENAI_API_KEY=secret"}, []string{"OPENAI_API_KEY", "CODEX_API_KEY"}, "codex_home_login"); got != "env_api_key" {
		t.Fatalf("API-key spawn environment auth source = %q, want env_api_key", got)
	}
	if got := AuthSourceFromEnv([]string{"CODEX_API_KEY=secret"}, []string{"OPENAI_API_KEY", "CODEX_API_KEY"}, "codex_home_login"); got != "env_api_key" {
		t.Fatalf("alternate API-key spawn environment auth source = %q, want env_api_key", got)
	}
	if got := AuthSourceFromEnv([]string{"OPENAI_API_KEY="}, []string{"OPENAI_API_KEY", "CODEX_API_KEY"}, "codex_home_login"); got != "codex_home_login" {
		t.Fatalf("empty API-key spawn environment auth source = %q, want fallback", got)
	}
}

func TestArchiveFailureLogCapsRetainedDiagnosticAfterRedaction(t *testing.T) {
	secret := "github_pat_0123456789abcdefghijklmnopqrstuvwxyz"
	boundaryGoogleAPIKey := "AIza0123456789abcdefghijklmnopqrstuvwxy"
	raw := append([]byte("token="+secret+"\n"), bytes.Repeat([]byte("x"), MaxVendorLogBytes-len("token="+secret+"\n")-21)...)
	raw = append(raw, '\n')
	raw = append(raw, boundaryGoogleAPIKey...)
	raw = append(raw, '\n')
	raw = append(raw, bytes.Repeat([]byte("x"), 300)...)
	env := &envelope.Envelope{Status: envelope.StatusError, Error: &envelope.Error{Code: "seat_unavailable"}}
	ArchiveFailureLog(t.TempDir(), env, raw)
	if env.VendorLog == nil {
		t.Fatal("failed turn did not retain a capped diagnostic")
	}
	stored, err := os.ReadFile(env.VendorLog.BlobPath)
	if err != nil {
		t.Fatalf("read retained log: %v", err)
	}
	if len(stored) > MaxVendorLogBytes+len(vendorLogTruncationNote) || !bytes.HasSuffix(stored, vendorLogTruncationNote) || bytes.Contains(stored, []byte(secret)) || bytes.Contains(stored, []byte(boundaryGoogleAPIKey[:10])) {
		t.Fatalf("capped retained log = bytes:%d tail:%q", len(stored), stored[max(0, len(stored)-len(vendorLogTruncationNote)):])
	}
}

func TestArchiveFailureLogRedactsOneKiBJWTThatCrossesRetentionBoundary(t *testing.T) {
	jwt := "eyJ" + strings.Repeat("a", 340) + "." + strings.Repeat("b", 340) + "." + strings.Repeat("c", 340)
	raw := append(bytes.Repeat([]byte("x"), MaxVendorLogBytes-17), append([]byte(" "), []byte(jwt)...)...)
	raw = append(raw, bytes.Repeat([]byte("tail"), 64)...)
	env := &envelope.Envelope{Status: envelope.StatusError, Error: &envelope.Error{Code: "seat_unavailable"}}
	ArchiveFailureLog(t.TempDir(), env, raw)
	if env.VendorLog == nil {
		t.Fatal("failed turn did not retain its capped diagnostic")
	}
	stored, err := os.ReadFile(env.VendorLog.BlobPath)
	if err != nil {
		t.Fatalf("read retained log: %v", err)
	}
	if bytes.Contains(stored, []byte(jwt[:64])) || !bytes.Contains(stored, []byte("[REDACTED]")) {
		t.Fatalf("boundary-crossing JWT survived redaction: tail=%q", stored[max(0, len(stored)-128):])
	}
}

func TestArchiveFailureLogDoesNotCreateUnreferencedBlobForProviderNotStarted(t *testing.T) {
	root := filepath.Join(t.TempDir(), "blobs")
	env := &envelope.Envelope{
		Status: envelope.StatusError,
		Error:  &envelope.Error{Code: "provider_invocation_failed", ProviderNotStarted: true},
	}
	ArchiveFailureLog(root, env, []byte(`{"token":"opaque-provider-token"}`))
	if env.VendorLog != nil {
		t.Fatalf("turn that did not start retained an unreferenced vendor blob: %+v", env.VendorLog)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("turn that did not start wrote a blob root: %v", err)
	}
}
