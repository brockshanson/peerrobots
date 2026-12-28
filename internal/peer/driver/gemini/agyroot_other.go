//go:build !linux

package gemini

var onlyRootCanReplace = func(string) bool { return false }
