package sitepipe

import (
	"errors"
	"regexp"
	"strings"
)

var (
	usingLine  = regexp.MustCompile(`(?i)^using\s`)
	paramBlock = regexp.MustCompile(`(?i)^param\s*\(`)
	namedBlock = regexp.MustCompile(`(?i)^(?:begin|process|end|clean|dynamicparam)\s*\{`)

	errUnclear = errors.New("peer could not add this job's named sites to this script. Run it again without a using line, a param(...) block or a begin, process or end block at the top")
)

func firstLine(s string) (int, error) {
	at := 0
	for {
		i, err := skipSpace(s, at)
		if err != nil {
			return 0, err
		}
		if !usingLine.MatchString(s[i:]) {
			break
		}
		for i < len(s) && s[i] != '\n' && s[i] != ';' {
			if i, err = skipToken(s, i); err != nil {
				return 0, err
			}
		}
		at = min(i+1, len(s))
	}
	i, err := skipSpace(s, at)
	attributed := false
	for err == nil && i < len(s) && s[i] == '[' {
		attributed = true
		if i, err = skipToken(s, i); err == nil {
			i, err = skipSpace(s, i)
		}
	}
	if err == nil && paramBlock.MatchString(s[i:]) {
		if at, err = skipToken(s, i+strings.IndexByte(s[i:], '(')); err == nil {
			i, err = skipSpace(s, at)
		}
	} else if attributed {
		return at, nil
	}
	if err == nil && namedBlock.MatchString(s[i:]) {
		err = errUnclear
	}
	return at, err
}

func skipSpace(s string, i int) (int, error) {
	for i < len(s) {
		switch rest := s[i:]; {
		case strings.ContainsRune(" \t\r\n;", rune(s[i])):
			i++
		case strings.HasPrefix(rest, "<#"), s[i] == '#':
			var err error
			if i, err = skipToken(s, i); err != nil {
				return 0, err
			}
		default:
			return i, nil
		}
	}
	return i, nil
}

func skipToken(s string, i int) (int, error) {
	until := func(from int, end string) (int, error) {
		n := strings.Index(s[min(from, len(s)):], end)
		if n < 0 {
			return 0, errUnclear
		}
		return from + n + len(end), nil
	}
	rest := s[i:]
	switch {
	case strings.HasPrefix(rest, "@'"), strings.HasPrefix(rest, `@"`):
		return until(i+2, "\n"+rest[1:2]+"@")
	case strings.HasPrefix(rest, "<#"):
		return until(i+2, "#>")
	case rest[0] == '#' && (i == 0 || strings.ContainsRune(" \t\r\n;,(){}[]|&=", rune(s[i-1]))):
		if n := strings.IndexByte(rest, '\n'); n >= 0 {
			return i + n, nil
		}
		return len(s), nil
	case rest[0] == '`':
		return min(i+2, len(s)), nil
	case rest[0] == '\'':
		return until(i+1, "'")
	case rest[0] == '"':
		return skipUntil(s, i+1, '"')
	case rest[0] == '(':
		return skipUntil(s, i+1, ')')
	case rest[0] == '[':
		return skipUntil(s, i+1, ']')
	case rest[0] == '{':
		return skipUntil(s, i+1, '}')
	}
	return i + 1, nil
}

func skipUntil(s string, i int, end byte) (int, error) {
	for i < len(s) && s[i] != end {
		var err error
		switch {
		case end != '"' || s[i] == '`':
			i, err = skipToken(s, i)
		case strings.HasPrefix(s[i:], "$("):
			i, err = skipToken(s, i+1)
		default:
			i++
		}
		if err != nil {
			return 0, err
		}
	}
	if i >= len(s) {
		return 0, errUnclear
	}
	return i + 1, nil
}
