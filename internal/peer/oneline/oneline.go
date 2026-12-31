// Package oneline keeps text that an agent chose on one line of a page.
package oneline

import (
	"strconv"
	"strings"
	"unicode"
)

// Text escapes what a name could use to hide or fake a line, on a pipe as well.
func Text(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) || r == unicode.ReplacementChar {
			b.WriteString(strings.Trim(strconv.QuoteRuneToASCII(r), "'"))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
