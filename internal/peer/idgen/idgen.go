// Package idgen mints engagement identifiers.
//
// contracts §1: an engagement_id is a minted, opaque, immutable join key —
// `eng_` followed by a 26-character lowercase Crockford base32 ULID. ULID
// rather than UUIDv4 because it is lexically time-sortable, which makes the
// registry directory and the event stream sort chronologically for free.
package idgen

import (
	"crypto/rand"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"

	"github.com/oklog/ulid/v2"
)

// A MonotonicEntropy is NOT safe for concurrent use (oklog/ulid documents
// this), and the MCP server runs tools/call handlers concurrently, so two
// asks can mint at once. entropyMu serializes it; the race detector caught
// the unguarded read on the first concurrent test.
var (
	entropyMu sync.Mutex
	entropy   io.Reader = ulid.Monotonic(rand.Reader, 0)
)

// Test-only fixture seams prevent ambient variables from reusing real identities.
var fixtureOverridesAllowed = func() bool { return flag.Lookup("test.v") != nil }

func fixtureOverride(name string) string {
	if !fixtureOverridesAllowed() {
		return ""
	}
	return os.Getenv(name)
}

// NewEngagementID mints eng_<26-char lowercase Crockford base32 ULID>.
// PEER_ENGAGEMENT_ID is a Go-test-only deterministic seam, not a general
// identity source. It deliberately applies to every idgen caller in a test
// binary, including the MCP server; PEER_NOW, by contrast, is parsed only by
// the CLI status command. Child-worker and provider environments also remove
// this seam, and registry.Create rejects any resulting collision.
func NewEngagementID() (string, error) {
	if fixed := fixtureOverride("PEER_ENGAGEMENT_ID"); fixed != "" {
		if !validEngagementID(fixed) {
			return "", fmt.Errorf("idgen: PEER_ENGAGEMENT_ID must be eng_ followed by a 26-character lowercase Crockford ULID")
		}
		return fixed, nil
	}
	entropyMu.Lock()
	id, err := ulid.New(ulid.Now(), entropy)
	entropyMu.Unlock()
	if err != nil {
		return "", fmt.Errorf("idgen: mint ulid: %w", err)
	}
	// ulid.ULID.String() renders uppercase Crockford base32; the schema
	// (engagement.v1.json, event.v2.json) requires lowercase.
	return "eng_" + toLowerASCII(id.String()), nil
}

func validEngagementID(id string) bool {
	if len(id) != len("eng_")+26 || !strings.HasPrefix(id, "eng_") {
		return false
	}
	for _, c := range id[len("eng_"):] {
		if !strings.ContainsRune("0123456789abcdefghjkmnpqrstvwxyz", c) {
			return false
		}
	}
	return true
}

var delegationIDPattern = regexp.MustCompile(`^dlg_[0-9abcdefghjkmnpqrstvwxyz]{26}$`)

// ValidDelegationID reports whether id is a well-formed dlg_ handle.
func ValidDelegationID(id string) bool { return delegationIDPattern.MatchString(id) }

// NewDelegationID mints dlg_<26-char lowercase Crockford base32>: 128 bits
// of crypto/rand, encoded exactly like an eng_ ULID but never touching the
// monotonic `entropy` source eng_ shares across concurrent mints — a
// delegation id has no ordering property to protect, only uniqueness, so
// there is nothing here for the mutex above to serialize.
//
// PEER_DELEGATION_ID is the matching Go-test-only seam for fixtures that need
// a stable delegation id; like PEER_ENGAGEMENT_ID, child workers do not
// inherit it.
func NewDelegationID() (string, error) {
	if fixed := fixtureOverride("PEER_DELEGATION_ID"); fixed != "" {
		if !ValidDelegationID(fixed) {
			return "", fmt.Errorf("idgen: PEER_DELEGATION_ID must be dlg_ followed by 26 lowercase Crockford base32 characters")
		}
		return fixed, nil
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("idgen: mint delegation id: %w", err)
	}
	return "dlg_" + toLowerASCII(ulid.ULID(raw).String()), nil
}

func toLowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}
