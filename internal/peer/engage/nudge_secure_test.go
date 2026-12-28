package engage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestNudgeSecureReaderInitialAndLockedRefusal(t *testing.T) {
	for _, mode := range []string{"initial", "locked_error", "locked_snapshot"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			opts := testNudgeOptions(root)
			workdir := filepath.Join(root, "worktree")
			handle := "recorded"
			row := nudgeTestRow("eng_secure_nudge", "gemini", &registry.ContinuationRef{Kind: "conversation", ID: &handle, Scope: envelope.ScopeAnySession}, &workdir)
			if err := registry.Create(opts.RegistryRoot, row); err != nil {
				t.Fatal(err)
			}
			launcher := &echoResumeLauncher{fakeLauncher: fakeLauncher{seat: "gemini"}, response: filepath.Join(root, "response")}
			resolveCalls := 0
			opts.ResolveLauncher = func(_ string, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
				resolveCalls++
				return launcher, model, effort, nil
			}
			calls := 0
			opts.LoadRow = func(root, id string) (*registry.Row, error) {
				calls++
				if mode == "initial" || mode == "locked_error" && calls == 2 {
					return nil, fmt.Errorf("fixture secure refusal")
				}
				loaded, err := registry.Load(root, id)
				if err == nil && mode == "locked_snapshot" && calls == 2 {
					loaded.Name = "different-admitted-row"
				}
				return loaded, err
			}
			before := nudgeFixtureInventory(t, root)
			_, err := Nudge(context.Background(), row.EngagementID, "followup", opts)
			var read *NudgeRowReadError
			var admission *NudgeAdmissionError
			if err == nil || launcher.calls != 0 || (mode == "locked_snapshot" && (!errors.As(err, &admission) || admission.Reason != "row_read_changed")) || (mode != "locked_snapshot" && !errors.As(err, &read)) {
				t.Fatalf("secure refusal lost: mode%s calls%d err%v", mode, launcher.calls, err)
			}
			if mode == "initial" && resolveCalls != 0 {
				t.Fatal("resolver ran before secure initial refusal")
			}
			expected := 2
			if mode == "initial" {
				expected = 1
			}
			if calls != expected {
				t.Fatalf("reader count %d want%d", calls, expected)
			}
			if !reflect.DeepEqual(before, nudgeFixtureInventory(t, root)) {
				t.Fatal("secure refusal wrote before admission")
			}
		})
	}
}
