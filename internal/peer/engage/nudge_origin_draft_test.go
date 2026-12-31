package engage

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func draftMCPNudgeRow(t *testing.T) *registry.Row {
	t.Helper()
	b, e := os.ReadFile(filepath.Join("..", "registry", "testdata", "mcp_storage", "valid-single.json"))
	if e != nil {
		t.Fatal(e)
	}
	r, e := registry.DecodeStoredRow(b)
	if e != nil {
		t.Fatal(e)
	}
	h := "portable-recorded"
	r.Tenure = "bounded"
	r.State = registry.StateIdle
	r.Turns = 1
	r.Continuation = &registry.ContinuationRef{Kind: "conversation", ID: &h, Scope: envelope.ScopeAnySession}
	if _, e = registry.EncodeStoredRow(r); e != nil {
		t.Fatal(e)
	}
	return r
}
func TestDraftNudgeMCPOriginInitialAndCAS(t *testing.T) {
	for _, mode := range []string{"initial", "CAS_current", "CAS_verified"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			opts := testNudgeOptions(root)
			mcp := draftMCPNudgeRow(t)
			raw, e := registry.EncodeStoredRow(mcp)
			if e != nil {
				t.Fatal(e)
			}
			plainRaw, _ := json.Marshal(mcp)
			var plain registry.Row
			if e = json.Unmarshal(plainRaw, &plain); e != nil {
				t.Fatal(e)
			}
			row := &plain
			if mode == "initial" {
				row = mcp
			}
			if e = registry.Create(opts.RegistryRoot, row); e != nil {
				t.Fatal(e)
			}
			launcher := &echoResumeLauncher{fakeLauncher: fakeLauncher{seat: "codex"}, response: filepath.Join(root, "response")}
			resolves := 0
			var expected map[string]string
			opts.ResolveLauncher = func(_ string, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
				resolves++
				if mode == "CAS_current" {
					if e := os.WriteFile(filepath.Join(opts.RegistryRoot, row.EngagementID+".json"), raw, 0600); e != nil {
						t.Fatal(e)
					}
					if _, e := registry.TrustAll(opts.RegistryRoot); e != nil {
						t.Fatal(e)
					}
					expected = nudgeFixtureInventory(t, root)
				}
				return launcher, model, effort, nil
			}
			if mode == "CAS_verified" {
				reads := 0
				opts.LoadRow = func(root, id string) (*registry.Row, error) {
					reads++
					if reads == 2 {
						return mcp, nil
					}
					return registry.Load(root, id)
				}
			}
			if mode != "CAS_current" {
				expected = nudgeFixtureInventory(t, root)
			}
			_, e = Nudge(context.Background(), row.EngagementID, "must refuse", opts)
			var origin *NudgeOriginUnsupportedError
			if !errors.As(e, &origin) || launcher.calls != 0 {
				t.Fatal("origin refusal missing", e, launcher.calls)
			}
			want := 1
			if mode == "initial" {
				want = 0
			}
			if resolves != want {
				t.Fatal("resolver boundary", resolves, want)
			}
			if !reflect.DeepEqual(expected, nudgeFixtureInventory(t, root)) {
				t.Fatal("origin refusal changed fixture effects")
			}
		})
	}
}
