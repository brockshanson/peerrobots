package bead

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/peerrobots/peerrobots/internal/testutil/beadtest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/testutil/fakecli/bdflags"
)

var fixtureLedgerConnectionKeys = []string{"BEADS_DOLT_SERVER_HOST", "BEADS_DOLT_SERVER_PORT", "BEADS_DOLT_PORT", "BEADS_DOLT_SERVER_SOCKET", "BEADS_DOLT_SERVER_USER", "BEADS_DOLT_PASSWORD", "BEADS_DOLT_SERVER_TLS", "BEADS_DOLT_SHARED_SERVER", "BEADS_DOLT_SERVER_MODE", "BEADS_CREDENTIALS_FILE", "PEER_BOUND_ORDINARY"}

func TestMain(m *testing.M) {
	// The legacy-env mutant deliberately removes every marker. A copied fake
	// must dispatch its fixed protocol by argv or fail closed, never run tests.
	if name := filepath.Base(os.Args[0]); name == "bd" || name == "bd.exe" {
		if len(os.Args) == 2 && os.Args[1] == "legacy-probe" {
			got := map[string]string{}
			for _, key := range []string{"BEADS_DIR", "BEADS_DB", "BD_DB", "BEADS_DOLT_SERVER_DATABASE", "BEADS_DOLT_DATA_DIR"} {
				got[key] = os.Getenv(key)
			}
			json.NewEncoder(os.Stdout).Encode(got)
			os.Exit(0)
		}
		os.Exit(36)
	}
	if os.Getenv("PEER_TEST_BOUND_LEDGER_CHILD") == "1" {

		if len(os.Args) < 4 || os.Args[1] != "-C" {
			os.Exit(31)
		}
		got := map[string]string{}
		for _, key := range append([]string{"BEADS_DIR", "BEADS_DB", "BD_DB", "BEADS_DOLT_SERVER_DATABASE", "BEADS_DOLT_DATA_DIR"}, fixtureLedgerConnectionKeys...) {
			got[key] = os.Getenv(key)
		}
		cwd, e := os.Getwd()
		if e != nil || cwd != os.Args[2] {
			os.Exit(32)
		}
		if os.Args[3] == "probe" {
			json.NewEncoder(os.Stdout).Encode(got)
			os.Exit(0)
		}
		if err := bdflags.Check(os.Args[1:]); err != nil {
			os.Exit(35)
		}
		f, err := os.OpenFile(os.Getenv("PEER_TEST_BOUND_LEDGER_CAPTURE"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			os.Exit(33)
		}
		json.NewEncoder(f).Encode(struct {
			Operation string
			Env       map[string]string
		}{os.Args[3], got})
		f.Close()
		switch os.Args[3] {
		case "show":
			if os.Args[4] == "fixture-created" {
				os.Stdout.WriteString(`[{"id":"fixture-created","status":"in_progress","assignee":"peer-hire"}]`)
				break
			}
			os.Stdout.WriteString(`[{"id":"fixture-parent"}]`)
		case "create":
			os.Stdout.WriteString(`{"id":"fixture-created"}`)
		case "dep", "update", "comments", "close":
		default:
			os.Exit(34)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestBoundLedgerRoutingEnvironment(t *testing.T) {
	selectors := []string{"BEADS_DIR", "BEADS_DB", "BD_DB", "BEADS_DOLT_SERVER_DATABASE", "BEADS_DOLT_DATA_DIR"}
	for _, hostile := range []bool{false, true} {
		t.Run(map[bool]string{false: "clean", true: "hostile"}[hostile], func(t *testing.T) {
			t.Setenv("PEER_TEST_BOUND_LEDGER_CHILD", "1")
			for _, key := range selectors {
				value := ""
				if hostile {
					value = "owned-other-project"
				}
				t.Setenv(key, value)
			}
			for _, key := range fixtureLedgerConnectionKeys {
				t.Setenv(key, "owned-fixture-"+key)
			}
			exe, e := os.Executable()
			if e != nil {
				t.Fatal(e)
			}
			root, e := filepath.EvalSymlinks(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			r, e := trustedRunner(t, exe, root)
			if e != nil {
				t.Fatal(e)
			}
			raw, e := r.(CLIRunner).runBound(context.Background(), "probe")
			if e != nil {
				t.Fatal("owned fake ledger failed", e)
			}
			got := map[string]string{}
			if json.Unmarshal([]byte(raw), &got) != nil {
				t.Fatal("invalid owned fixture capture")
			}
			for _, key := range selectors {
				if got[key] != "" {
					t.Error("project selector inherited", key)
				}
			}
			for _, key := range fixtureLedgerConnectionKeys {
				if got[key] != "owned-fixture-"+key {
					t.Error("configured connectivity/ordinary env lost", key)
				}
			}

			capture := filepath.Join(t.TempDir(), "owned-ledger-capture.jsonl")
			t.Setenv("PEER_TEST_BOUND_LEDGER_CAPTURE", capture)
			if e := r.(ParentReader).CheckParent(context.Background(), "fixture-parent"); e != nil {
				t.Fatal("parent fake", e)
			}
			id, e := r.Create(context.Background(), "fixture", "fixture", "fixture-parent", "peer-hire")
			if e != nil || id != "fixture-created" {
				t.Fatal("create fake", e)
			}
			for _, op := range []func() error{func() error { return r.Claim(context.Background(), id, "peer-hire") }, func() error { return r.Release(context.Background(), id, "peer-hire", "fixture") }, func() error { return r.Comment(context.Background(), id, "fixture") }, func() error { return r.Close(context.Background(), id, "fixture") }} {
				if e := op(); e != nil {
					t.Fatal("operation fake", e)
				}
			}
			rawCapture, e := os.ReadFile(capture)
			if e != nil {
				t.Fatal(e)
			}
			var operations []string
			for _, line := range strings.Split(strings.TrimSpace(string(rawCapture)), "\n") {
				var c struct {
					Operation string
					Env       map[string]string
				}
				if json.Unmarshal([]byte(line), &c) != nil {
					t.Fatal("invalid operation capture")
				}
				operations = append(operations, c.Operation)
				for _, key := range selectors {
					if c.Env[key] != "" {
						t.Error("operation inherited selector", c.Operation, key)
					}
				}
				for _, key := range fixtureLedgerConnectionKeys {
					if c.Env[key] != "owned-fixture-"+key {
						t.Error("operation lost connectivity", c.Operation, key)
					}
				}
			}
			if !reflect.DeepEqual(operations, []string{"show", "create", "dep", "update", "show", "comments", "update", "comments", "close"}) {
				t.Fatal("missing operation control", operations)
			}
		})
	}
}

func TestBoundLedgerEnvironmentKeysCaseInsensitive(t *testing.T) {
	parent := []string{"bEaDs_DiR=hostile", "beads_db=hostile", "bd_db=hostile", "Beads_Dolt_Server_Database=hostile", "beads_dolt_data_dir=hostile", "beads_dolt_server_password=ownedfixture", "BEADS_DOLT_SERVER_HOST=ownedfixture", "ORDINARY=ownedfixture"}
	got := boundLedgerEnv(parent)
	want := strings.Join(parent[5:], "\n")
	if strings.Join(got, "\n") != want {
		t.Fatal("routing environment filter is not exact/case-insensitive")
	}
	if strings.Join(parent, "\n") != "bEaDs_DiR=hostile\nbeads_db=hostile\nbd_db=hostile\nBeads_Dolt_Server_Database=hostile\nbeads_dolt_data_dir=hostile\nbeads_dolt_server_password=ownedfixture\nBEADS_DOLT_SERVER_HOST=ownedfixture\nORDINARY=ownedfixture" {
		t.Fatal("parent environment mutated")
	}
}

func TestBoundLedgerLeavesLegacyEnvironmentUnchanged(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(exe)
	if e != nil {
		t.Fatal(e)
	}
	bin := t.TempDir()
	name := "bd"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if e = os.WriteFile(filepath.Join(bin, name), data, 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PEER_TEST_BOUND_LEDGER_CHILD", "1")
	t.Setenv("PEER_TEST_BOUND_LEDGER_LEGACY", "1")
	keys := []string{"BEADS_DIR", "BEADS_DB", "BD_DB", "BEADS_DOLT_SERVER_DATABASE", "BEADS_DOLT_DATA_DIR"}
	for _, key := range keys {
		t.Setenv(key, "owned-legacy-selection")
	}
	root := t.TempDir()
	beadtest.Trust(t, SetTrust, root)
	t.Chdir(root)
	raw, e := (CLIRunner{}).run(context.Background(), "legacy-probe")
	if e != nil {
		t.Fatal("owned legacy fake", e)
	}
	var got map[string]string
	if json.Unmarshal([]byte(raw), &got) != nil {
		t.Fatal("invalid legacy fixture")
	}
	for _, key := range keys {
		if got[key] != "owned-legacy-selection" {
			t.Error("legacy selection environment changed", key)
		}
	}
}

func TestBoundLedgerCopiedFixtureDispatchWithoutEnvironment(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(exe)
	if e != nil {
		t.Fatal(e)
	}
	name := "bd"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	fake := filepath.Join(t.TempDir(), name)
	if e = os.WriteFile(fake, data, 0700); e != nil {
		t.Fatal(e)
	}
	for _, arg := range []string{"legacy-probe", "unknown-command"} {
		t.Run(arg, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, fake, arg)
			cmd.Env = []string{}
			var out bytes.Buffer
			cmd.Stdout = &out
			e := cmd.Run()
			if ctx.Err() != nil {
				t.Fatal("copied fixture did not dispatch promptly")
			}
			if arg == "unknown-command" {
				exit, ok := e.(*exec.ExitError)
				if !ok || exit.ExitCode() != 36 {
					t.Fatal("unknown copied command fell through fixture dispatch", e)
				}
				return
			}
			if e != nil {
				t.Fatal("known copied command failed without environment", e)
			}
			var got map[string]string
			if json.Unmarshal(out.Bytes(), &got) != nil || len(got) != 5 {
				t.Fatal("invalid fixed legacy fixture response")
			}
			for key, value := range got {
				if value != "" {
					t.Error("empty environment fixture inherited value", key)
				}
			}
		})
	}
}
