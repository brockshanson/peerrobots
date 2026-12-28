package shelltext

import "strings"

var powerShellQuotes = strings.NewReplacer("'", "''", "\u2018", "\u2018\u2018", "\u2019", "\u2019\u2019", "\u201a", "\u201a\u201a", "\u201b", "\u201b\u201b")

func PowerShell(s string) string { return "'" + powerShellQuotes.Replace(s) + "'" }

func POSIX(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func Quote(platform, s string) string {
	if platform == "windows" {
		return PowerShell(s)
	}
	return POSIX(s)
}

func Run(platform, program string) string {
	if platform == "windows" {
		return "& " + PowerShell(program)
	}
	return POSIX(program)
}

func Terminal(platform string) string {
	if platform == "windows" {
		return "PowerShell"
	}
	return "a terminal"
}
