package driver

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

// SeatIdentity records the executable and credential channel selected for a
// provider turn. Paths and credential values are deliberately not retained.
// A nil binary digest or version means the driver could not establish that
// fact; it must never substitute a requested or measured value.
type SeatIdentity struct {
	SHA256     *string
	Version    *string
	AuthSource string
	Tier       Tier
}

// SeatIdentityProvider is optional so test and third-party launchers remain
// usable. Production seat drivers implement it before an envelope is stored.
type SeatIdentityProvider interface {
	SeatIdentity() SeatIdentity
}

// AttachSeatIdentity copies invocation facts into a durable envelope.
func AttachSeatIdentity(env *envelope.Envelope, identity SeatIdentity) {
	if env == nil {
		return
	}
	env.SeatSHA256 = identity.SHA256
	env.SeatVersion = identity.Version
	env.AuthSource = identity.AuthSource
	if identity.Tier != "" {
		env.DriverTier = string(identity.Tier)
	}
}

// IdentityForExecutable records the exact file named by the spawn path. A
// bare command is resolved once for attribution only; resolution/hash failure
// is represented as null rather than as an invented digest.
func IdentityForExecutable(path, version, authSource string, tier Tier) SeatIdentity {
	return IdentityForResolvedExecutable(ResolveExecutable(path), version, authSource, tier)
}

func IdentityForPackageEntry(path, version, authSource string, tier Tier) SeatIdentity {
	return IdentityForResolvedPackageEntry(ResolveExecutable(path), version, authSource, tier)
}

func ResolveExecutable(path string) string {
	if path == "" {
		return ""
	}
	if resolved, err := exec.LookPath(path); err == nil {
		path = resolved
	} else if filepath.Base(path) == path {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	return RealProgram(path, resolved)
}

func IdentityForResolvedExecutable(path, version, authSource string, tier Tier) SeatIdentity {
	return identityForResolvedFile(path, version, authSource, tier, true)
}

func IdentityForResolvedPackageEntry(path, version, authSource string, tier Tier) SeatIdentity {
	return identityForResolvedFile(path, version, authSource, tier, false)
}

func identityForResolvedFile(path, version, authSource string, tier Tier, requireNative bool) SeatIdentity {
	identity := SeatIdentity{AuthSource: authSource, Tier: tier}
	if strings.TrimSpace(version) != "" {
		v := strings.TrimSpace(version)
		identity.Version = &v
	}
	if path == "" {
		return identity
	}
	file, err := os.Open(path)
	if err != nil {
		return identity
	}
	defer file.Close()
	if requireNative {
		if isCredentialShim(path, file) {
			return identity
		}
		if !isNativeExecutable(file) {
			return identity
		}
	} else if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return identity
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return identity
	}
	digest := hex.EncodeToString(sum.Sum(nil))
	identity.SHA256 = &digest
	return identity
}

// IdentityForSHA256 records a digest previously established by the same
// immutable executable handoff. It avoids reopening a frozen executable after
// a turn merely to reproduce a fact already verified before spawn.
func IdentityForSHA256(digest, version, authSource string, tier Tier) SeatIdentity {
	identity := IdentityForExecutable("", version, authSource, tier)
	if len(digest) != sha256.Size*2 {
		return identity
	}
	if _, err := hex.DecodeString(digest); err != nil || strings.ToLower(digest) != digest {
		return identity
	}
	identity.SHA256 = &digest
	return identity
}

// AuthSourceFromEnv describes the credential channel that the exact spawn
// environment enables. Only the variable name is examined; a value is never
// retained. The fallback documents the non-environment channel a driver set
// up (for example a scoped OAuth home).
func AuthSourceFromEnv(env []string, apiKeyNames []string, fallback string) string {
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || value == "" {
			continue
		}
		for _, apiKeyName := range apiKeyNames {
			if name == apiKeyName {
				return "env_api_key"
			}
		}
	}
	return fallback
}

func EnvCredentialPresent(env []string, names []string) bool {
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || value == "" {
			continue
		}
		for _, candidate := range names {
			if name == candidate {
				return true
			}
		}
	}
	return false
}

func isCredentialShim(path string, file *os.File) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat", ".ps1":
		return true
	}
	header := make([]byte, 128)
	n, err := file.Read(header)
	if err != nil && err != io.EOF {
		return true
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return true
	}
	if bytes.HasPrefix(header[:n], []byte("#!")) {
		return true
	}
	return false
}

// isNativeExecutable accepts the three seat-binary formats. Anything else is
// unavailable provenance rather than an authoritative hash: wrappers and
// package-manager launchers are not the executable that ran.
func isNativeExecutable(file *os.File) bool {
	header := make([]byte, 128)
	n, err := file.Read(header)
	if err != nil && err != io.EOF {
		return false
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return false
	}
	return nativeExecutableHeader(header[:n])
}

func nativeExecutableHeader(header []byte) bool {
	if bytes.HasPrefix(header, []byte("\x7fELF")) || bytes.HasPrefix(header, []byte("MZ")) {
		return true
	}
	for _, magic := range [][]byte{
		{0xfe, 0xed, 0xfa, 0xce}, {0xce, 0xfa, 0xed, 0xfe}, // Mach-O 32-bit
		{0xfe, 0xed, 0xfa, 0xcf}, {0xcf, 0xfa, 0xed, 0xfe}, // Mach-O 64-bit
		{0xca, 0xfe, 0xba, 0xbe}, {0xbe, 0xba, 0xfe, 0xca}, // Mach-O universal
	} {
		if bytes.HasPrefix(header, magic) {
			return true
		}
	}
	return false
}

const wholeOrUnclosedQuote = `\\"(?:[^"\\\n]|\\\\\\"|\\[^"\n])*(?:\\"|$)` +
	`|"(?:[^"\\\n]|\\.)*(?:"|$)` +
	`|\\?'(?:[^'\\\n]|\\.)*(?:'|$)`

const secretName = `(?:access[_-]?token|refresh[_-]?token|id[_-]?token|api[_-]?key|authorization|password|secret|token)`

var (
	bearerCredential   = regexp.MustCompile(`(?i)\bbearer[[:space:]]+[^[:space:]]+`)
	assignedCredential = regexp.MustCompile(`(?im)(^|[^A-Za-z0-9])([A-Za-z0-9_-]*?` + secretName + `)\b\\?["']?[[:space:]]*[:=][[:space:]]*(?:(` + wholeOrUnclosedQuote + `)([^[:space:],;}\]]*)|\[REDACTED\]|\\?["']?[^[:space:],;}\]]+(?:[,;}\]][^[:space:],;}\]"'\\]+)*)`)
	schemeCredential   = regexp.MustCompile(`(?i)(\bauthorization\\?["']?[[:space:]]*[:=][[:space:]]*\\?["']?)[a-z]+[ \t]+[^[:space:],;"'\\]+`)
	nextSecretOpens    = regexp.MustCompile(`(?i)` + secretName + `\\?["']?[[:space:]]*[:=][[:space:]]*\\?["']$`)
	startsWithWord     = regexp.MustCompile(`^[A-Za-z0-9]`)
	githubToken        = regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9_]{20,}\b`)
	openAIToken        = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}\b`)
	googleAPIKey       = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)
	googleOAuthToken   = regexp.MustCompile(`\b(?:ya29\.[A-Za-z0-9_-]+|1/[/][A-Za-z0-9_-]+)\b`)
	jwtCredential      = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`)
	githubPAT          = regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]+\b`)
)

// RedactVendorLog removes credential-shaped values while retaining the
// surrounding provider diagnostic. It intentionally operates before either
// the blob write or error projection so one failure cannot retain two forms
// of the same secret.
func RedactVendorLog(raw []byte) []byte {
	redacted := bearerCredential.ReplaceAll(raw, []byte("Bearer [REDACTED]"))
	redacted = schemeCredential.ReplaceAll(redacted, []byte("$1[REDACTED]"))
	redacted = redactAssigned(redacted)
	redacted = githubToken.ReplaceAll(redacted, []byte("[REDACTED]"))
	redacted = openAIToken.ReplaceAll(redacted, []byte("[REDACTED]"))
	redacted = googleAPIKey.ReplaceAll(redacted, []byte("[REDACTED]"))
	redacted = googleOAuthToken.ReplaceAll(redacted, []byte("[REDACTED]"))
	redacted = jwtCredential.ReplaceAll(redacted, []byte("[REDACTED]"))
	return githubPAT.ReplaceAll(redacted, []byte("[REDACTED]"))
}

func redactAssigned(raw []byte) []byte {
	var out []byte
	for {
		at := assignedCredential.FindSubmatchIndex(raw)
		if at == nil {
			return append(out, raw...)
		}
		out = append(append(out, raw[:at[5]]...), "=[REDACTED]"...)
		end := at[1]
		// A quote closed by the start of other text was never closed, so the value has no known end.
		if at[6] >= 0 && (startsWithWord.Match(raw[at[8]:at[9]]) || nextSecretOpens.Match(raw[at[6]:at[7]])) {
			end = len(raw)
			if line := bytes.IndexByte(raw[at[1]:], '\n'); line >= 0 {
				end = at[1] + line
			}
		}
		raw = raw[end:]
	}
}

// ArchiveFailureLog stores a redacted provider diagnostic before a driver's
// scoped home can be discarded. Log archival never changes the provider's
// terminal classification; a blob-write failure is disclosed as a warning.
func ArchiveFailureLog(blobRoot string, env *envelope.Envelope, raw []byte) {
	if env == nil || env.Status == envelope.StatusSuccess {
		return
	}
	if env.Error != nil {
		env.Error.Message = string(RedactVendorLog([]byte(env.Error.Message)))
		if env.Error.ProviderNotStarted {
			return
		}
	}
	if len(raw) == 0 {
		return
	}
	// Keep a small lookahead beyond the archived cap while recognizing a token:
	// a fixed-format token starting just before the boundary must never leave a
	// clear prefix in the retained blob. Redact before applying the stored-size
	// cap so the truncation marker cannot split a credential.
	redacted := CapVendorLog(RedactVendorLog(boundVendorLogForRedaction(raw)))
	ref, err := blob.Write(blobRoot, redacted)
	if err != nil {
		env.Warnings = append(env.Warnings, envelope.Warning{
			Code:    "vendor_log_capture_failed",
			Message: fmt.Sprintf("could not archive redacted vendor log: %v", err),
		})
		return
	}
	env.VendorLog = &envelope.VendorLog{
		SHA256:   ref.SHA256,
		Store:    blob.StoreName,
		BlobPath: ref.Path,
		Bytes:    ref.Bytes,
	}
}

// MaxVendorLogBytes caps one retained diagnostic before it reaches the blob
// store. The cap appends a boundary marker for the redactor and an explicit
// truncation note for the operator reading the retained evidence.
const MaxVendorLogBytes = 1 << 20

const vendorLogRedactionLookahead = 64 << 10

var vendorLogTruncationNote = []byte("\n[peer: vendor log truncated at 1048576 bytes]\n")

// CapVendorLog bounds a retained diagnostic and makes the loss explicit.
func CapVendorLog(raw []byte) []byte {
	if len(raw) <= MaxVendorLogBytes {
		return raw
	}
	limited := append([]byte(nil), raw[:MaxVendorLogBytes]...)
	return append(limited, vendorLogTruncationNote...)
}

func boundVendorLogForRedaction(raw []byte) []byte {
	limit := MaxVendorLogBytes + vendorLogRedactionLookahead
	if len(raw) <= limit {
		return raw
	}
	return raw[:limit]
}

// ReadCappedVendorLog reads enough of a provider file to redact a value that
// crosses the retained boundary; only the capped, redacted result is retained.
func ReadCappedVendorLog(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, MaxVendorLogBytes+vendorLogRedactionLookahead))
}
