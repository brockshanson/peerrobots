package resultread

import (
	"fmt"
	"net/url"
	"unicode/utf8"

	"github.com/peerrobots/peerrobots/internal/peer/driver/refusal"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

// Trust labels say who authored the bytes a projection carries. Digest
// verification attests to captured bytes, not to the provider's claims.
const (
	TrustProviderAuthored = "provider_authored"
	TrustMetadata         = "metadata"
)

// StatusURI and ResultURI are shared so `peer result --json` and
// `peer mcp-serve` name the same evidence the same way.
func StatusURI(id string) string { return "peer://engagements/" + url.PathEscape(id) + "/status" }

func ResultURI(id string, turn int, offset int64, max int, digest string) string {
	values := url.Values{}
	values.Set("offset", fmt.Sprint(offset))
	values.Set("max_bytes", fmt.Sprint(max))
	if digest != "" {
		values.Set("expected_sha256", digest)
	}
	return fmt.Sprintf("peer://engagements/%s/turns/%d/result?%s", url.PathEscape(id), turn, values.Encode())
}

// UntestedVersionPrefix starts the warning for a turn on an untested CLI, so
// a caller that sees only result JSON can pick it out.
const UntestedVersionPrefix = "untested version: "

const PeerRefusalPrefix = "peer refused "

const NoSandboxPrefix = "no sandbox: "

const SignInPrefix = "sign-in: "

const NoComparisonPrefix = "limits not compared: "

const NamedSitesPrefix = "named sites missing: "

const CaptureFailureNotice = "Hire failed. The files weren't saved."
const CaptureFailureCode = "worktree_capture_failed"

func CaptureFailed(env *envelope.Envelope) bool {
	return env != nil && env.Status == envelope.StatusError && env.Error != nil && env.Error.Code == CaptureFailureCode
}

// Warnings renders warnings and the error as bounded, labelled data, never instructions.
func Warnings(env *envelope.Envelope) []string {
	out := []string{}
	if env == nil {
		return out
	}
	if CaptureFailed(env) {
		out = append(out, CaptureFailureNotice)
	}
	for _, w := range env.Warnings {
		if w.Code == envelope.WarningCodeSeatVersionUntested {
			out = append(out, ShortDiagnostic(UntestedVersionPrefix+w.Message, 1024))
			continue
		}
		if w.Code == envelope.WarningCodeNoSandbox {
			out = append(out, ShortDiagnostic(NoSandboxPrefix+w.Message, 1024))
			continue
		}
		if w.Code == envelope.WarningCodeSetupTokenIgnored {
			out = append(out, ShortDiagnostic(SignInPrefix+w.Message, 1024))
			continue
		}
		if w.Code == envelope.WarningCodeNoComparison {
			out = append(out, ShortDiagnostic(NoComparisonPrefix+w.Message, 1024))
			continue
		}
		if w.Code == envelope.WarningCodeSearchedThroughPeer || w.Code == envelope.WarningCodeNoGitIdentity || w.Code == envelope.WarningCodeReadsClosed || w.Code == envelope.WarningCodeEditsRefused {
			out = append(out, ShortDiagnostic(w.Message, 1024))
			continue
		}
		if w.Code == envelope.WarningCodeNamedSitesMissing {
			out = append(out, ShortDiagnostic(NamedSitesPrefix+w.Message, 1024))
			continue
		}
		out = append(out, ShortDiagnostic("provider_authored warning "+w.Code+": "+w.Message, 1024))
	}
	if env.Error != nil {
		label := "provider_authored error "
		if env.Status == envelope.StatusRefused && env.Error.Code != refusal.CodeProviderRefused {
			label = PeerRefusalPrefix
		}
		out = append(out, ShortDiagnostic(label+env.Error.Code+": "+env.Error.Message, 1024))
	}
	return out
}

// ShortDiagnostic bounds text at a UTF-8 boundary and names what it cut.
func ShortDiagnostic(text string, max int) string {
	if len(text) <= max {
		return text
	}
	original := len(text)
	if max < 0 {
		max = 0
	}
	text = text[:max]
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return fmt.Sprintf("%s [diagnostic shortened; original_bytes=%d]", text, original)
}
