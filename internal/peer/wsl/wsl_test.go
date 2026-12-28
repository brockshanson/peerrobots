package wsl

import (
	"reflect"
	"testing"
)

func TestDetectWSLTruthTable(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   Inputs
		want Info
	}{
		{"ordinary Linux", Inputs{ProcVersion: "Linux version 6.8.0", OSRelease: "6.8.0-generic"}, Info{}},
		{"binfmt interop", Inputs{WSLInteropPresent: true}, Info{Detected: true, InteropPresent: true}},
		{"Microsoft proc version", Inputs{ProcVersion: "Linux version 5.15.153.1-microsoft-standard-WSL2"}, Info{Detected: true}},
		{"Microsoft osrelease case insensitive", Inputs{OSRelease: "6.6.87.2-MICROSOFT-standard-WSL2"}, Info{Detected: true}},
		{"distro environment", Inputs{DistroName: "Ubuntu-24.04"}, Info{Detected: true, DistroName: "Ubuntu-24.04"}},
		{"binfmt flags retained for doctor", Inputs{WSLInteropPresent: true, WSLInteropEntry: "enabled\nflags: PF\n"}, Info{Detected: true, InteropPresent: true, InteropBinfmtFlags: "PF"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Detect(tc.in); got != tc.want {
				t.Fatalf("Detect(%+v) = %+v, want %+v", tc.in, got, tc.want)
			}
		})
	}
	if got, want := (Info{Detected: true, DistroName: "Ubuntu"}).Detail(), "WSL2 (distro Ubuntu)"; got != want {
		t.Fatalf("Detail() = %q, want %q", got, want)
	}
}

func TestStripInteropEnvOnlyChangesWSLChildren(t *testing.T) {
	base := []string{"PATH=/usr/bin", "WSL_INTEROP=/run/WSL/123_interop", "WSL_DISTRO_NAME=Ubuntu", "WSLENV=FOO/u", "TERM=xterm"}
	if got := StripInteropEnv(base, false); !reflect.DeepEqual(got, base) {
		t.Fatalf("non-WSL StripInteropEnv() = %q, want unchanged %q", got, base)
	}
	if got, want := StripInteropEnv(base, true), []string{"PATH=/usr/bin", "TERM=xterm"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("WSL StripInteropEnv() = %q, want %q", got, want)
	}
}

func TestCurrentIgnoresForwardedWSLSignalsOffLinux(t *testing.T) {
	signals := Inputs{WSLInteropPresent: true, ProcVersion: "microsoft", DistroName: "Ubuntu"}
	for _, goos := range []string{"darwin", "windows"} {
		if got := currentForOS(goos, signals); got != (Info{}) {
			t.Fatalf("currentForOS(%q, WSL signals) = %+v, want no WSL classification", goos, got)
		}
	}
	if got := currentForOS("linux", signals); !got.Detected {
		t.Fatalf("currentForOS(linux, WSL signals) = %+v, want detected", got)
	}
}
