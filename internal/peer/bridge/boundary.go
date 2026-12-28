package bridge

import (
	"unicode"
	"unicode/utf8"
)

// Unadmitted is what a rejected host-authored field renders as. Deliberately
// the same constant internal/peer/status uses, restated rather than
// imported: the two packages guard different boundaries and must be free to
// evolve independently — a shared constant is coupling, an equal string is
// convention. boundary_test.go pins the equality.
const Unadmitted = "(unadmitted)"

// Report counts what the boundary did, so it is observable holding rather
// than merely asserted (the EventFieldsRejected pattern).
type Report struct {
	// HostFieldsRejected counts host-authored fields replaced by
	// Unadmitted during AdmitReceipt.
	HostFieldsRejected int
}

func admitHostID(v string, rep *Report) string {
	if namePattern.MatchString(v) {
		return v
	}
	rep.HostFieldsRejected++
	return Unadmitted
}

// admitHostText admits a free-text host field (version, display): printable
// (no control characters, which is where terminal-escape smuggling lives),
// valid UTF-8, non-empty, and bounded.
func admitHostText(v string, maxLen int, rep *Report) string {
	if v == "" || len(v) > maxLen || !utf8.ValidString(v) {
		rep.HostFieldsRejected++
		return Unadmitted
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			rep.HostFieldsRejected++
			return Unadmitted
		}
	}
	return v
}

// AdmitReceipt returns a copy of the receipt whose host-authored fields
// have crossed the boundary — each admitted verbatim or replaced by
// Unadmitted and counted. It never mutates its argument and never rejects
// the receipt as a whole: admission is per-field, and what the boundary did
// is readable off the Report.
func AdmitReceipt(r Receipt, rep *Report) Receipt {
	out := r
	out.Host.ID = admitHostID(r.Host.ID, rep)
	out.Host.Version = admitHostText(r.Host.Version, 64, rep)
	if r.Host.Display != "" {
		out.Host.Display = admitHostText(r.Host.Display, 128, rep)
	}
	return out
}
