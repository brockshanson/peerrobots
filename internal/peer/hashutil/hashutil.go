// Package hashutil owns both the computation and the wire-encoding rule for
// peerrobots' sha256 hex digests (brief refs, envelope refs, response blobs,
// admission grants, bridge receipts) — one implementation, so a digest
// computed for a write and a digest validated to read it can never disagree
// by construction.
package hashutil

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
)

// SHA256HexLength is the digit count of a lowercase hex SHA-256 digest.
const SHA256HexLength = sha256.Size * 2

// SHA256HexPattern is the wire pattern for an unprefixed SHA-256 digest,
// reused verbatim by MCP tool schemas so the JSON Schema regex and the Go
// validator below can never drift from each other.
const SHA256HexPattern = `^[0-9a-f]{64}$`

var sha256HexRe = regexp.MustCompile(SHA256HexPattern)

// ValidSHA256Hex reports whether digest is a full lowercase hex SHA-256.
// Callers needing a 40-char git revision or an abbreviated/tagged
// representation have a different contract and must not use this.
func ValidSHA256Hex(digest string) bool {
	return len(digest) == SHA256HexLength && sha256HexRe.MatchString(digest)
}

// SHA256Hex returns the lowercase hex sha256 digest of data, matching
// SHA256HexPattern.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
