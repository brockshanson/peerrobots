//go:build windows

package procjob

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestContainedHelper(t *testing.T) {
	if os.Getenv("PEER_CONTAINED_HELPER") == "1" {
		if os.WriteFile(os.Getenv("PEER_CONTAINED_MARKER"), []byte("executed"), 0600) != nil {
			os.Exit(17)
		}
		os.Exit(0)
	}
}
func TestStartContainedSetupFailureBeforeExecution(t *testing.T) {
	for _, strict := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy_fallback", true: "contained_refusal"}[strict], func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "executed")
			cmd := exec.Command(os.Args[0], "-test.run=^TestContainedHelper$")
			cmd.Env = append(os.Environ(), "PEER_CONTAINED_HELPER=1", "PEER_CONTAINED_MARKER="+marker)
			job, e := startWithJobFactory(cmd, strict, func(string) (*Job, error) { return nil, errors.New("owned job setup refusal") })
			if job != nil {
				defer job.Close()
				t.Fatal("injected failure returned job")
			}
			if !strict {
				if e != nil {
					t.Fatal(e)
				}
				if e = cmd.Wait(); e != nil {
					t.Fatal(e)
				}
				if _, e = os.Stat(marker); e != nil {
					t.Fatal("legacy positive never executed", e)
				}
				return
			}
			if e == nil || cmd.ProcessState == nil {
				t.Fatal("strict child was not refused and reaped", e)
			}
			if _, e = os.Stat(marker); !os.IsNotExist(e) {
				t.Fatal("strict setup failure executed child", e)
			}
		})
	}
}
