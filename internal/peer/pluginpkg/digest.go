package pluginpkg

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io/fs"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
)

// PayloadDigestPrefix marks the algorithm in a bridge.CapabilityDoc's
// payload_digest, so a reader never has to guess what the hex means.
const PayloadDigestPrefix = "sha256:"

// TreeDigest summarizes a plugin tree shipped verbatim (Codex's checked-in
// marketplace plugin) as "sha256:<hex>" over its sorted relative paths and
// file contents. The capability document is left out: it is where the
// digest is stamped, and it carries host.version, which varies by machine
// without the payload changing.
func TreeDigest(tree fs.FS) (string, error) {
	h := sha256.New()
	fmt.Fprint(h, "tree\x00")
	if err := digestFiles(h, tree); err != nil {
		return "", err
	}
	return PayloadDigestPrefix + hex.EncodeToString(h.Sum(nil)), nil
}

// EmitDigest summarizes what EmitFS would install for host from payload,
// without emitting it: the payload's files plus everything else Emit reads
// to decide its output, which is the host's Layout, its CapabilityDecl and
// the contract version. A change to any of them changes the digest. A
// change to Emit's transform code with all of those unchanged does not; a
// release that rewrites how files are emitted should move one of them.
func EmitDigest(payload fs.FS, host string) (string, error) {
	layout, ok := Layouts[host]
	if !ok {
		return "", fmt.Errorf("pluginpkg: unknown host %q", host)
	}
	decl, ok := CapabilityDecls[host]
	if !ok {
		return "", fmt.Errorf("pluginpkg: host %q has a Layout but no CapabilityDecls entry", host)
	}
	if err := validatePayload(payload); err != nil {
		return "", err
	}
	inputs, err := json.Marshal(struct {
		Contract   string
		DocVersion string
		Layout     Layout
		Decl       CapabilityDecl
	}{bridge.ContractVersion, bridge.CapabilityDocVersion, layout, decl})
	if err != nil {
		return "", fmt.Errorf("pluginpkg: digest emit inputs for %q: %w", host, err)
	}
	h := sha256.New()
	fmt.Fprintf(h, "emit\x00%s\x00", inputs)
	if err := digestFiles(h, payload); err != nil {
		return "", err
	}
	return PayloadDigestPrefix + hex.EncodeToString(h.Sum(nil)), nil
}

func digestFiles(h hash.Hash, tree fs.FS) error {
	err := fs.WalkDir(tree, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || p == bridge.CapabilityDocumentPath {
			return nil
		}
		raw, err := fs.ReadFile(tree, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(raw)
		fmt.Fprintf(h, "%s\x00%s\x00", p, hex.EncodeToString(sum[:]))
		return nil
	})
	if err != nil {
		return fmt.Errorf("pluginpkg: digest plugin tree: %w", err)
	}
	return nil
}
