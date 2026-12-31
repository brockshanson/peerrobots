package seats_test

import (
	"context"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/doctor"
	"github.com/peerrobots/peerrobots/internal/peer/ledger"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

func TestRegistryFourthSeatFlowsToEveryDerivedList(t *testing.T) {
	roster := seats.Registry{
		{Name: "codex", Ask: true, Hire: true, LedgerPool: "codex"},
		{Name: "gemini", Ask: true, Hire: true, LedgerPool: "gemini"},
		{Name: "claude", Ask: true, Hire: true, LedgerPool: "claude"},
		{Name: "copilot", Ask: true, Hire: true, LedgerPool: "copilot"},
	}

	for _, tc := range []struct {
		name string
		got  []string
		want []string
	}{
		{"names", roster.Names(), []string{"codex", "gemini", "claude", "copilot"}},
		{"ask", roster.AskNames(), []string{"codex", "gemini", "claude", "copilot"}},
		{"hire", roster.HireNames(), []string{"codex", "gemini", "claude", "copilot"}},
		{"ledger pools", roster.LedgerPools(), []string{"codex", "gemini", "claude", "copilot"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !reflect.DeepEqual(tc.got, tc.want) {
				t.Fatalf("%s = %v, want %v", tc.name, tc.got, tc.want)
			}
		})
	}
}

func TestRegistryReachesEveryRosterSurface(t *testing.T) {
	roster := seats.Default()
	wantAll := roster.Names()
	if got := askseat.Seats; !reflect.DeepEqual(got, wantAll) {
		t.Fatalf("askseat.Seats = %v, want registry %v", got, wantAll)
	}
	if got := askseat.AskSeats; !reflect.DeepEqual(got, roster.AskNames()) {
		t.Fatalf("askseat.AskSeats = %v, want registry %v", got, roster.AskNames())
	}
	if got := askseat.HireSeats; !reflect.DeepEqual(got, roster.HireNames()) {
		t.Fatalf("askseat.HireSeats = %v, want registry %v", got, roster.HireNames())
	}

	summaries, err := ledger.Aggregate(nil, ledger.Pricebook{})
	if err != nil {
		t.Fatal(err)
	}
	gotPools := make([]string, 0, len(summaries))
	for _, summary := range summaries {
		gotPools = append(gotPools, summary.Pool)
	}
	if !reflect.DeepEqual(gotPools, roster.LedgerPools()) {
		t.Fatalf("ledger pools = %v, want registry %v", gotPools, roster.LedgerPools())
	}

	report := doctor.Collect(context.Background(), doctor.Dependencies{
		Getenv:   func(string) string { return "" },
		Home:     func() (string, error) { return t.TempDir(), nil },
		LookPath: func(string) (string, error) { return "", fs.ErrNotExist },
	})
	gotDoctorSeats := make([]string, 0, len(report.Seats))
	for _, seat := range report.Seats {
		gotDoctorSeats = append(gotDoctorSeats, seat.Seat)
	}
	if !reflect.DeepEqual(gotDoctorSeats, wantAll) {
		t.Fatalf("doctor seats = %v, want registry %v", gotDoctorSeats, wantAll)
	}
}

func TestEveryRegistrySeatHasAskResolverAndHireSeatsHaveHireResolver(t *testing.T) {
	for _, seat := range seats.Default() {
		t.Run(seat.Name, func(t *testing.T) {
			if !seat.Ask {
				t.Fatalf("registry seat %q must be askable until ResolveLauncher has a separate capability", seat.Name)
			}
			launcher, model, _, err := askseat.ResolveLauncher(seat.Name, "", "", func(string) string { return "" }, nil)
			if err != nil || launcher == nil || model == "" {
				t.Fatalf("ResolveLauncher(%q) = %T, %q, %v", seat.Name, launcher, model, err)
			}
			if !seat.Hire {
				return
			}
			launcher, model, _, err = askseat.ResolveHireLauncher(seat.Name, "", "", func(name string) string {
				return map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "sk-ant-oat01-fake-fake-fake-fake-fake"}[name]
			}, nil)
			if err != nil || launcher == nil || model == "" {
				t.Fatalf("ResolveHireLauncher(%q) = %T, %q, %v", seat.Name, launcher, model, err)
			}
		})
	}
}

func TestCopilotHireIsWithheldOnNativeWindows(t *testing.T) {
	roster := seats.DefaultForPlatform("windows")
	for _, seat := range roster.HireNames() {
		if seat == "copilot" {
			t.Fatalf("native Windows hire roster advertises copilot: %v", roster.HireNames())
		}
	}
	refusal := seats.HireRefusalFor("copilot", "windows")
	if refusal != nil && !strings.Contains(refusal.Error(), "DNS") {
		t.Errorf("refusal = %q, want the DNS gap named", refusal.Error())
	}
	if refusal == nil || refusal.Reason != seats.HireRefusalNativeWindowsUnfenced || refusal.Seat != "copilot" || refusal.Platform != "windows" {
		t.Fatalf("native Windows copilot refusal = %+v", refusal)
	}
}
