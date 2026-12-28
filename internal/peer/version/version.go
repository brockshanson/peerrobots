// Package version compares the semantic versions reported by seat binaries.
package version

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Relation is the semantic relationship between an installed and measured
// version. Uncomparable means at least one input is not a valid semantic
// version; it is deliberately distinct from Older so diagnostics do not make
// an ordering claim they cannot support.
type Relation uint8

const (
	Uncomparable Relation = iota
	Older
	Equal
	Newer
)

// Compare returns the semantic relationship between installed and measured.
// It accepts already-normalized version strings; driver-specific prefixes such
// as "agy " or "codex-cli " belong to the driver that owns that output.
func Compare(installed, measured string) Relation {
	left, leftOK := parse(strings.TrimSpace(installed))
	right, rightOK := parse(strings.TrimSpace(measured))
	if !leftOK || !rightOK {
		return Uncomparable
	}
	return left.compare(right)
}

// DriftMessage supplies the common wording for version drift disclosures.
// installedLabel and measuredLabel include the product names and versions,
// while consequence states what the unchanged fence claims mean.
func DriftMessage(installedLabel, measuredLabel, consequence string) string {
	verb := "differs from"
	switch Compare(lastVersion(installedLabel), lastVersion(measuredLabel)) {
	case Older:
		verb = "is older than"
	case Newer:
		verb = "is newer than"
	}
	message := fmt.Sprintf("installed %s %s measured %s", installedLabel, verb, measuredLabel)
	if consequence != "" {
		message += "; " + consequence
	}
	return message
}

func lastVersion(label string) string {
	parts := strings.Fields(label)
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1]
}

type semver struct {
	major, minor, patch uint64
	pre                 []identifier
}

type identifier struct {
	text    string
	numeric bool
	number  uint64
}

var semverPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

func parse(raw string) (semver, bool) {
	m := semverPattern.FindStringSubmatch(raw)
	if len(m) == 0 {
		return semver{}, false
	}
	parts := [3]uint64{}
	for i := range parts {
		parsed, err := strconv.ParseUint(m[i+1], 10, 64)
		if err != nil {
			return semver{}, false
		}
		parts[i] = parsed
	}
	v := semver{major: parts[0], minor: parts[1], patch: parts[2]}
	if m[4] == "" {
		return v, true
	}
	for _, text := range strings.Split(m[4], ".") {
		id := identifier{text: text}
		if allDigits(text) {
			if len(text) > 1 && text[0] == '0' {
				return semver{}, false
			}
			number, err := strconv.ParseUint(text, 10, 64)
			if err != nil {
				return semver{}, false
			}
			id.numeric, id.number = true, number
		}
		v.pre = append(v.pre, id)
	}
	return v, true
}

func (v semver) compare(other semver) Relation {
	for _, pair := range [][2]uint64{{v.major, other.major}, {v.minor, other.minor}, {v.patch, other.patch}} {
		if pair[0] < pair[1] {
			return Older
		}
		if pair[0] > pair[1] {
			return Newer
		}
	}
	if len(v.pre) == 0 || len(other.pre) == 0 {
		if len(v.pre) == len(other.pre) {
			return Equal
		}
		if len(v.pre) == 0 {
			return Newer
		}
		return Older
	}
	for i := 0; i < len(v.pre) && i < len(other.pre); i++ {
		left, right := v.pre[i], other.pre[i]
		if left.numeric && right.numeric {
			if left.number < right.number {
				return Older
			}
			if left.number > right.number {
				return Newer
			}
			continue
		}
		if left.numeric != right.numeric {
			if left.numeric {
				return Older
			}
			return Newer
		}
		if left.text < right.text {
			return Older
		}
		if left.text > right.text {
			return Newer
		}
	}
	if len(v.pre) < len(other.pre) {
		return Older
	}
	if len(v.pre) > len(other.pre) {
		return Newer
	}
	return Equal
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
