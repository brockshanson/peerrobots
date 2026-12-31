package fence

import "strings"

// ReadsLabel and ReadsSummary describe a launch with no read limit.
const (
	ReadsLabel   = "reads"
	ReadsLimit   = "not limited"
	ReadsSummary = "Not limited, apart from the credential files that the secrets line says are hidden: assume the agent can open any other file your account can read. Every byte it reads goes to its provider."
)

var limitedReads = map[string][2]string{
	"project":  {"your project", "Enforced: the agent can open only the project (not files there that look like credentials), its own folder, attachments, installed programs and system files. Every byte it reads goes to its provider."},
	"worktree": {"its own folder", "Enforced: the agent can open only its own folder, what you attach, installed programs and system files. Every byte it reads goes to its provider."},
	"build":    {"its worktree and build tools", "Enforced: the agent can open only its worktree, the repository's Git history, installed programs, package caches, this checkout's installed dependencies, folders that policy.yaml lists under hire_reads, and system files. Every byte it reads goes to its provider."},
}

// ReadWords names a role's read limit and says what it holds.
func ReadWords(limit string) (word, summary string) {
	if words, ok := limitedReads[limit]; ok {
		return words[0], words[1]
	}
	return ReadsLimit, ReadsSummary
}

// Label is the word people read for a slat. The fs slat only ever limited
// writes, and printing it as "fs" let readers assume it covered reads too.
// JSON keeps the slat's own name.
func Label(slat Slat) string {
	if slat == SlatFS {
		return "writes"
	}
	return string(slat)
}

var modeWords = map[Slat]map[string]string{
	SlatFS:       {"readonly": "none", "worktree": "its own folder", "live": "your checkout"},
	SlatLedger:   {"none": "none", "read": "read only", "write": "read and write"},
	SlatNet:      {"deny": "blocked", "allow": "allowed"},
	SlatServices: {"deny": "blocked", "allow": "allowed"},
	SlatSecrets:  {"deny": "withheld", "inherit": "passed through"},
}

// LimitWords says what one slat holds. An unenforced slat never prints the mode
// that was asked for: "net: blocked" with a caveat is still read as blocked.
func LimitWords(slat Slat, p SlatProfile) string {
	if p.Mode == ModeUnknown {
		return "unknown"
	}
	if p.Enforcement == Honor {
		return "not enforced"
	}
	if p.Enforcement == Brokered {
		return "only through peer"
	}
	if words := netWords(p); slat == SlatNet && words != "" {
		return words
	}
	if words, ok := modeWords[slat][p.Mode]; ok {
		return words
	}
	return p.Mode
}

func LimitsLine(p Profile, readLimit string) string {
	parts := make([]string, 0, len(AllSlats)+1)
	for _, slat := range AllSlats {
		sp, ok := p[slat]
		if !ok {
			continue
		}
		parts = append(parts, Label(slat)+": "+LimitWords(slat, sp))
		if slat == SlatFS {
			word, _ := ReadWords(readLimit)
			parts = append(parts, ReadsLabel+": "+word)
		}
	}
	return strings.Join(parts, " · ")
}
