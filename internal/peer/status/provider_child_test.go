package status

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func startTestLeaseWithChild(t *testing.T, dir, engagementID, host string, providerPid int) {
	t.Helper()
	handle, _, err := supervisor.Start(supervisor.Options{
		EngagementID:  engagementID,
		DriverTier:    "cli",
		LeaseDir:      dir,
		TTL:           time.Hour,
		RenewInterval: time.Hour,
		Host:          host,
	})
	if err != nil {
		t.Fatalf("supervisor.Start: %v", err)
	}
	t.Cleanup(handle.Stop)
	handle.SetProviderPid(providerPid)
}

func TestQuery_ProviderChild_CrossHostGate(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_xhost", registry.StateInvoking))
	startTestLeaseWithChild(t, dir, "eng_xhost", "elsewhere-host", 99999)

	report, err := Query(Options{
		RegistryRoot: dir, LeaseDir: dir, Host: "reading-host",
		LogDir: filepath.Join(dir, "no-events"),
		Probe:  func(int) bool { return true },
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 1 {
		t.Fatalf("got %d snapshots, want 1", len(report.Snapshots))
	}
	snap := report.Snapshots[0]
	if snap.ProviderPid == nil || *snap.ProviderPid != 99999 {
		t.Fatalf("ProviderPid = %v, want 99999 (recorded fact, unaffected by the host gate)", snap.ProviderPid)
	}
	if snap.ProviderChildKnown {
		t.Fatalf("ProviderChildKnown = true, want false — cross-host lease is not comparable")
	}
	if snap.ProviderChildPresent {
		t.Fatal("ProviderChildPresent = true on a cross-host lease — must never be inferred as present when Known is false")
	}
	jsonOut, err := FormatJSON(report)
	if err != nil {
		t.Fatalf("FormatJSON: %v", err)
	}
	if !strings.Contains(jsonOut, `"provider_child_present": "unknown"`) {
		t.Fatalf("FormatJSON did not render provider_child_present: unknown:\n%s", jsonOut)
	}
	human := FormatDetail(report)
	if !strings.Contains(human, "unknown (cross-host lease)") {
		t.Fatalf("FormatDetail did not render the cross-host unknown label:\n%s", human)
	}
}

func TestQuery_ProviderChild_SameHostProbe(t *testing.T) {
	const host = "test-host"

	t.Run("alive", func(t *testing.T) {
		dir := t.TempDir()
		writeRow(t, dir, baseRow("eng_alive", registry.StateInvoking))
		startTestLeaseWithChild(t, dir, "eng_alive", host, 12345)

		report, err := Query(Options{
			RegistryRoot: dir, LeaseDir: dir, Host: host,
			LogDir: filepath.Join(dir, "no-events"),
			Probe:  func(int) bool { return true },
		})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		snap := report.Snapshots[0]
		if !snap.ProviderChildKnown || !snap.ProviderChildPresent {
			t.Fatalf("Known/Present = %v/%v, want true/true", snap.ProviderChildKnown, snap.ProviderChildPresent)
		}
	})

	t.Run("dead", func(t *testing.T) {
		dir := t.TempDir()
		writeRow(t, dir, baseRow("eng_dead", registry.StateInvoking))
		startTestLeaseWithChild(t, dir, "eng_dead", host, 12346)

		report, err := Query(Options{
			RegistryRoot: dir, LeaseDir: dir, Host: host,
			LogDir: filepath.Join(dir, "no-events"),
			Probe:  func(int) bool { return false },
		})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		snap := report.Snapshots[0]
		if !snap.ProviderChildKnown {
			t.Fatal("ProviderChildKnown = false, want true (same host, pid recorded)")
		}
		if snap.ProviderChildPresent {
			t.Fatal("ProviderChildPresent = true, want false (probe reported dead)")
		}
	})

	t.Run("no provider pid recorded at all", func(t *testing.T) {
		dir := t.TempDir()
		writeRow(t, dir, baseRow("eng_none", registry.StateInvoking))
		handle, _, err := supervisor.Start(supervisor.Options{
			EngagementID: "eng_none", DriverTier: "cli", LeaseDir: dir,
			TTL: time.Hour, RenewInterval: time.Hour, Host: host,
		})
		if err != nil {
			t.Fatalf("supervisor.Start: %v", err)
		}
		t.Cleanup(handle.Stop)

		report, err := Query(Options{
			RegistryRoot: dir, LeaseDir: dir, Host: host,
			LogDir: filepath.Join(dir, "no-events"),
			Probe:  func(int) bool { return true },
		})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		snap := report.Snapshots[0]
		if snap.ProviderPid != nil {
			t.Fatalf("ProviderPid = %v, want nil", snap.ProviderPid)
		}
		if snap.ProviderChildKnown {
			t.Fatal("ProviderChildKnown = true with no provider pid recorded, want false")
		}
		human := FormatDetail(report)
		if strings.Contains(human, "provider_pid:") {
			t.Fatalf("FormatDetail printed a provider_pid line with none recorded:\n%s", human)
		}
		jsonOut, err := FormatJSON(report)
		if err != nil {
			t.Fatalf("FormatJSON: %v", err)
		}
		if strings.Contains(jsonOut, "provider_child_present") {
			t.Fatalf("FormatJSON emitted provider_child_present with no provider pid recorded:\n%s", jsonOut)
		}
	})
}

func TestQuery_ProviderChild_ProbeExcludedFromVersion(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_ver", registry.StateInvoking))
	const childPid = 55555
	startTestLeaseWithChild(t, dir, "eng_ver", "test-host", childPid)

	queryOnce := func(childAlive bool) string {
		report, err := Query(Options{
			RegistryRoot: dir, LeaseDir: dir, Host: "test-host",
			LogDir: filepath.Join(dir, "no-events"),
			Probe: func(pid int) bool {
				if pid == childPid {
					return childAlive
				}
				return true
			},
		})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		return report.StatusVersion
	}

	vAlive := queryOnce(true)
	vDead := queryOnce(false)
	if vAlive != vDead {
		t.Fatalf("status_version changed from a probe-only flip (alive=%q dead=%q) — the query-time probe leaked into the version, which would make --if-version flap on every read", vAlive, vDead)
	}
}
