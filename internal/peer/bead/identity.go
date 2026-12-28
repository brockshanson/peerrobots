package bead

import (
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

var canonicalBeadID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,159}$`)

func ValidID(id string) bool { return canonicalBeadID.MatchString(id) }
func boundCreateID(out string) (string, error) {
	invalid := func() (string, error) { return "", errors.New("ledger_invalid_reply") }
	if !utf8.ValidString(out) {
		return invalid()
	}
	d := json.NewDecoder(strings.NewReader(out))
	tok, e := d.Token()
	if e != nil || tok != json.Delim('{') {
		return invalid()
	}
	seen := map[string]bool{}
	id := ""
	for d.More() {
		tok, e = d.Token()
		key, ok := tok.(string)
		if e != nil || !ok || seen[key] {
			return invalid()
		}
		seen[key] = true
		var raw json.RawMessage
		if d.Decode(&raw) != nil {
			return invalid()
		}
		if key == "id" {
			if json.Unmarshal(raw, &id) != nil {
				return invalid()
			}
		}
	}
	if tok, e = d.Token(); e != nil || tok != json.Delim('}') {
		return invalid()
	}
	if _, e = d.Token(); e != io.EOF {
		return invalid()
	}
	if !seen["id"] || !ValidID(id) {
		return invalid()
	}
	return id, nil
}

func boundShownID(out string) (string, error) {
	out = strings.TrimSpace(out)
	if strings.HasPrefix(out, "[") {
		d := json.NewDecoder(strings.NewReader(out))
		var rows []json.RawMessage
		if d.Decode(&rows) != nil || len(rows) != 1 {
			return "", errors.New("ledger_invalid_reply")
		}
		if _, err := d.Token(); err != io.EOF {
			return "", errors.New("ledger_invalid_reply")
		}
		out = string(rows[0])
	}
	return boundCreateID(out)
}
