// Package wsl recognizes WSL from host facts without assigning Linux-wide
// behavior to a WSL guest.
package wsl

import (
	"os"
	"runtime"
	"strings"
)

// Inputs are the host facts WSL exposes. Keeping them as values lets callers
// test the classification on non-Linux hosts without faking /proc.
type Inputs struct {
	WSLInteropPresent bool
	WSLInteropEntry   string
	ProcVersion       string
	OSRelease         string
	DistroName        string
}

// Info is the WSL classification relevant to Peer fences.
type Info struct {
	Detected           bool
	InteropPresent     bool
	DistroName         string
	InteropBinfmtFlags string
}

// Detect classifies a Linux guest as WSL when the interop binfmt entry, a
// Microsoft kernel string, or WSL_DISTRO_NAME establishes it. Any one signal
// is sufficient because WSL distributions differ in which proc files remain
// visible in containers and early boot.
func Detect(in Inputs) Info {
	distro := strings.TrimSpace(in.DistroName)
	return Info{
		Detected: in.WSLInteropPresent ||
			strings.Contains(strings.ToLower(in.ProcVersion), "microsoft") ||
			strings.Contains(strings.ToLower(in.OSRelease), "microsoft") ||
			distro != "",
		InteropPresent:     in.WSLInteropPresent,
		DistroName:         distro,
		InteropBinfmtFlags: binfmtFlags(in.WSLInteropEntry),
	}
}

func binfmtFlags(entry string) string {
	for _, line := range strings.Split(entry, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok && key == "flags" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// Detail is the operator-facing name used by doctor.
func (i Info) Detail() string {
	if !i.Detected {
		return ""
	}
	if i.DistroName != "" {
		return "WSL2 (distro " + i.DistroName + ")"
	}
	return "WSL2"
}

// Current reads the small set of local facts needed by Detect. A failed proc
// read is absence of that signal, not evidence that the host is not WSL.
func Current() Info {
	procVersion, _ := os.ReadFile("/proc/version")
	osRelease, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	interopEntry, interopErr := os.ReadFile("/proc/sys/fs/binfmt_misc/WSLInterop")
	return currentForOS(runtime.GOOS, Inputs{
		WSLInteropPresent: interopErr == nil,
		WSLInteropEntry:   string(interopEntry),
		ProcVersion:       string(procVersion),
		OSRelease:         string(osRelease),
		DistroName:        os.Getenv("WSL_DISTRO_NAME"),
	})
}

func currentForOS(goos string, in Inputs) Info {
	if goos != "linux" {
		return Info{}
	}
	return Detect(in)
}

// StripInteropEnv removes the variables that let a WSL child ask /init to
// execute on Windows. On non-WSL hosts it returns the original environment
// shape unchanged, preserving existing Linux behavior exactly.
func StripInteropEnv(env []string, detected bool) []string {
	if !detected {
		return append([]string(nil), env...)
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, ok := strings.Cut(kv, "=")
		if ok && (name == "WSL_INTEROP" || name == "WSL_DISTRO_NAME" || name == "WSLENV") {
			continue
		}
		out = append(out, kv)
	}
	return out
}
