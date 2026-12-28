package gemini

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSetupAgyDisclosure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("offline shell fixtures; Windows compile-only")
	}
	for _, tt := range []struct {
		name, version string
		override      bool
	}{
		{"matched", hostAgyPin, false},
		{"newer", "99.0.0", false},
		{"override", hostAgyPin, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "agy")
			marker := filepath.Join(dir, "ran")
			script := "#!/bin/sh\nif [ \"$1\" != --version ]; then exit 75; fi\nprintf version > " + "'" + marker + "'" + "\nprintf 'agy " + tt.version + "\\n'\n"
			if err := os.WriteFile(bin, []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			lookups := 0
			lookup := func(string) (string, error) { lookups++; return bin, nil }
			getenv := func(k string) string {
				if tt.override && k == "PEER_AGY_BIN" {
					return bin
				}
				return ""
			}
			gotPath, gotVersion, note := DetectAgyForSetup(getenv, lookup)
			realBin, err := filepath.EvalSymlinks(bin)
			if err != nil {
				t.Fatal(err)
			}
			if gotPath != realBin || gotVersion != tt.version {
				t.Fatalf("wrong resolved binary/version: %q %q note=%s", gotPath, gotVersion, note)
			}
			if _, err := os.Stat(marker); err != nil {
				t.Fatalf("bound version probe did not run: %v", err)
			}
			if tt.override && lookups != 0 {
				t.Fatalf("override consulted PATH %d times", lookups)
			}
			if tt.version == hostAgyPin {
				if note != "" {
					t.Fatalf("matched version warned: %s", note)
				}
			} else {
				for _, want := range []string{tt.version, hostAgyPin, "gemini's limits count as not enforced", "PEER_AGY_BIN"} {
					if !strings.Contains(note, want) {
						t.Errorf("disclosure missing %q: %s", want, note)
					}
				}
			}
			if strings.Contains(note, dir) {
				t.Fatalf("disclosure exposed installation path: %s", note)
			}
		})
	}
}

func TestSetupAgyDisclosure_ClassifiesEveryPlatformPin(t *testing.T) {
	for _, platform := range []string{"darwin", "linux", "windows"} {
		t.Run(platform, func(t *testing.T) {
			fixture, _, _ := MeasurementFor(platform)
			drift := CheckAgyVersionFor(fixture, platform)
			if drift.Absent || drift.Drifted || drift.Installed != fixture || drift.Pin != fixture {
				t.Fatalf("CheckAgyVersionFor(%q, %q) = %+v, want a matched platform pin", fixture, platform, drift)
			}
		})
	}
}

func TestSetupAgyAbsentAndInvalidOverride(t *testing.T) {
	for _, value := range []string{"", "relative-agy", "/not-a-real-wave-f-agy"} {
		t.Run(value, func(t *testing.T) {
			calls := 0
			lookup := func(string) (string, error) { calls++; return "", os.ErrNotExist }
			path, version, note := DetectAgyForSetup(func(k string) string {
				if k == "PEER_AGY_BIN" {
					return value
				}
				return ""
			}, lookup)
			if path != "" || version != "" {
				t.Fatalf("unusable binary reported usable: %q %q", path, version)
			}
			for _, want := range []string{hostAgyPin, "gemini's limits count as not enforced", "PEER_AGY_BIN"} {
				if !strings.Contains(note, want) {
					t.Errorf("missing %q: %s", want, note)
				}
			}
			if value == "" {
				if !strings.Contains(note, "agy not installed") {
					t.Fatalf("absence not named: %s", note)
				}
			} else if calls != 0 {
				t.Fatalf("invalid override fell back to PATH (%d lookups)", calls)
			}
		})
	}
}

func TestSetupAgyNonExecutableOverride(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix mode fixture; Windows compile-only")
	}
	bin := filepath.Join(t.TempDir(), "not-executable")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	path, version, note := DetectAgyForSetup(func(k string) string {
		if k == "PEER_AGY_BIN" {
			return bin
		}
		return ""
	}, func(string) (string, error) { calls++; return "", os.ErrNotExist })
	if path != "" || version != "" || calls != 0 || !strings.Contains(note, "not an executable regular file") || !strings.Contains(note, "gemini's limits count as not enforced") {
		t.Fatalf("nonexecutable override did not refuse without fallback: path=%q version=%q lookups=%d note=%s", path, version, calls, note)
	}
}

func TestSetupAgyInjectedProbeResolutionAndIdentity(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "agy")
	if e := os.WriteFile(bin, []byte("fixture executable"), 0755); e != nil {
		t.Fatal(e)
	}
	bin, _ = filepath.EvalSymlinks(bin)
	getenv := func(k string) string {
		if k == "HOME" || k == "XDG_CONFIG_HOME" {
			return root
		}
		return ""
	}
	lookups, probes := 0, 0
	lookup := func(name string) (string, error) {
		lookups++
		if name != "agy" {
			t.Fatal(name)
		}
		return bin, nil
	}
	probe := func(path string, args ...string) (string, error) {
		probes++
		if path != bin || strings.Join(args, " ") != "--version" {
			t.Fatal("wrong bound probe", path, args)
		}
		return "agy " + hostAgyPin, nil
	}
	p, v, n := DetectAgyForSetupWithProbe(getenv, lookup, probe)
	if p != bin || v != hostAgyPin || n != "" || lookups != 1 || probes != 1 {
		t.Fatal(p, v, n, lookups, probes)
	}
	changed := func(path string, args ...string) (string, error) {
		if e := os.WriteFile(path, []byte("different fixture binary identity after probe"), 0755); e != nil {
			t.Fatal(e)
		}
		return "agy " + hostAgyPin, nil
	}
	_, v, n = DetectAgyForSetupWithProbe(getenv, lookup, changed)
	if v != "" || !strings.Contains(n, "version unavailable") {
		t.Fatal("changed binary version attributed", v, n)
	}
	calls := 0
	_, v, _ = DetectAgyForSetupWithProbe(func(k string) string {
		if k == "PEER_AGY_BIN" {
			return "relative-invalid"
		}
		return getenv(k)
	}, func(string) (string, error) { calls++; return bin, nil }, probe)
	if v != "" || calls != 0 {
		t.Fatal("invalid override fell back", v, calls)
	}
}
