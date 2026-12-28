// Package toolsummary reduces literal command shapes to a closed vocabulary.
// It does not execute, expand, resolve PATH, or claim which executable ran.
package toolsummary

import "strings"

var binaries = map[string]bool{
	"rg": true, "git": true, "go": true, "npm": true, "node": true,
	"python3": true, "ls": true, "cat": true, "sed": true, "find": true,
	"grep": true, "pwd": true,
}

// Admit revalidates an untrusted mapper summary. No paths or prose survive.
func Admit(binary string, argc *int) (string, *int, bool) {
	if binary == "" && argc == nil {
		return "", nil, true
	}
	if binary == "other" && argc == nil {
		return "other", nil, true
	}
	if !binaries[binary] || argc == nil || *argc < 0 || *argc > 4096 {
		return "other", nil, false
	}
	n := *argc
	return binary, &n, true
}

// Parse accepts only literal words and one exact system-shell wrapper. This
// deliberately rejects valid but ambiguous shell programs: summary misses are
// preferable to presenting a guessed argv as an observed command.
func Parse(command string) (string, *int) {
	words, ok := literalWords(command)
	if !ok || len(words) == 0 {
		return "other", nil
	}
	if words[0] == "/bin/bash" || words[0] == "/bin/zsh" || words[0] == "/bin/sh" {
		if len(words) != 3 || (words[1] != "-lc" && words[1] != "-c") {
			return "other", nil
		}
		words, ok = literalWords(words[2])
		if !ok || len(words) == 0 {
			return "other", nil
		}
	}
	binary := words[0]
	// These are exact spellings, never filepath.Base of a provider-supplied path.
	switch binary {
	case "/bin/ls":
		binary = "ls"
	case "/bin/cat":
		binary = "cat"
	case "/bin/pwd":
		binary = "pwd"
	}
	n := len(words) - 1
	b, count, _ := Admit(binary, &n)
	return b, count
}

func literalWords(s string) ([]string, bool) {
	// Reject even quoted metacharacters: this is a shape classifier, not a shell
	// interpreter. Arguments are counted, never admitted as strings.
	if strings.ContainsAny(s, "\n\r\t\\$`;&|<>(){}*?[]#!~") {
		return nil, false
	}
	var words []string
	var word strings.Builder
	var quote byte
	started := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 32 || c == 127 {
			return nil, false
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				word.WriteByte(c)
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
			started = true
		case ' ':
			if started {
				words = append(words, word.String())
				word.Reset()
				started = false
			}
		default:
			word.WriteByte(c)
			started = true
		}
	}
	if quote != 0 {
		return nil, false
	}
	if started {
		words = append(words, word.String())
	}
	return words, len(words) <= 4097
}
