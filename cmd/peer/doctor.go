// Canonical doctor CLI adapter; shared command dispatch is integrated separately.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/doctor"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/setup"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
	"io"
	"runtime"
	"time"
)

const exitDoctorNotReady = 8
const doctorUsage = `usage: peer doctor [--json]

Check which agents are installed and signed in. Run each ready agent with a
scripted model, to see that its sandbox blocks what it should. Makes no model call.

ready       installed, and a local sign-in was found (not tested with the vendor)
signed out  installed, no sign-in found
blocked     installed, but an ask would fail; FIX says why
missing     not installed
unknown     could not tell

TESTED is the version peer's sandbox was tested on. A different version still
runs. Where peer tests an agent before each job, a passed test counts, whatever the version.

  --json   schemas/doctor.v1.json, with paths and evidence

Exits 0 when at least one agent is installed and every installed agent is ready,
8 otherwise.
`

type doctorReport = doctor.Report
type doctorSeat = doctor.Seat

var (
	doctorGeminiFence  func(string) gemini.FenceCheck
	doctorGeminiSignIn func(context.Context, string, string) error
	doctorPlatform     string
	doctorNow          func() time.Time
	doctorLinuxSetup   func() setup.AppArmorEnv
	doctorWSLInfo      = wsl.Current
	doctorRehearse     = rehearseSeat
)

var collectSeatsFn = func() doctor.Report {
	return doctor.Collect(context.Background(), doctor.Dependencies{GeminiFence: doctorGeminiFence, GeminiSignIn: doctorGeminiSignIn, Platform: doctorPlatform, WSLInfo: doctorWSLInfo, Now: doctorNow, LinuxSetup: doctorLinuxSetup})
}

var collectDoctorFn = func() doctor.Report {
	r := collectSeatsFn()
	if doctorRehearse != nil {
		selfCheckSeats(context.Background(), &r, doctorRehearse)
	}
	return r
}

func collectDoctor() doctor.Report { return collectDoctorFn() }
func collectDoctorWithHome(home func() (string, error)) doctor.Report {
	return doctor.Collect(context.Background(), doctor.Dependencies{Home: home, GeminiFence: doctorGeminiFence, Platform: doctorPlatform, WSLInfo: doctorWSLInfo, Now: doctorNow, LinuxSetup: doctorLinuxSetup})
}
func doctorAuthFix(path string, args ...string) string {
	return doctor.ShellCommand(runtime.GOOS, path, args...)
}
func doctorShellCommand(platform, path string, args ...string) string {
	return doctor.ShellCommand(platform, path, args...)
}
func runDoctor(args []string, stdout, stderr io.Writer) int {
	jsonMode := false
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonMode = true
		case "--help", "-h":
			verbUsage(stdout, "doctor")
			return exitOK
		default:
			fmt.Fprintln(stderr, "usage: peer doctor [--json]")
			return exitUsage
		}
	}
	r := collectDoctor()
	if jsonMode {
		if err := json.NewEncoder(stdout).Encode(r); err != nil {
			fmt.Fprintln(stderr, "peer doctor: cannot write report")
			return exitTransactionError
		}
	} else {
		prepareDoctorConsole(stdout)
		for _, line := range doctorLines(stdout, r) {
			if err := writeDoctorHumanLine(stdout, line); err != nil {
				fmt.Fprintln(stderr, "peer doctor: cannot write report")
				return exitTransactionError
			}
		}
	}
	if !r.Ready {
		return exitDoctorNotReady
	}
	return exitOK
}
