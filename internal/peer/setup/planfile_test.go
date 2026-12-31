package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func planFile(t *testing.T, env Env, path string) Plan {
	t.Helper()
	_, pl := planIsolated(t, PresetStandalone, nil, false)
	if err := WritePlanFile(env, path, pl); err != nil {
		t.Fatal(err)
	}
	return pl
}

func TestPlanFileRoundTripsThroughANewSetupFolder(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	path := filepath.Join(home, ".peerrobots", "plan.json")
	want := planFile(t, env, path)
	got, err := ReadPlanFile(path)
	if err != nil {
		t.Fatalf("the plan peer-setup just wrote was refused: %v", err)
	}
	if got.Digest != want.Digest {
		t.Fatalf("read digest %s, wrote %s", got.Digest, want.Digest)
	}
}

func TestWritePlanFileMakesNoOtherFolder(t *testing.T) {
	home := t.TempDir()
	_, pl := planIsolated(t, PresetStandalone, nil, false)
	err := WritePlanFile(testEnv(t, home, nil, nil), filepath.Join(home, "typo", "plan.json"), pl)
	if err == nil || !strings.Contains(err.Error(), "cannot stage plan") {
		t.Fatalf("err = %v, want a refusal to create a mistyped folder", err)
	}
	if _, err := os.Stat(filepath.Join(home, "typo")); !os.IsNotExist(err) {
		t.Fatalf("created a mistyped folder: %v", err)
	}
}

func TestAPlanThatWasJustReplacedIsOpenedAgain(t *testing.T) {
	replaced := time.Now().Add(20 * time.Millisecond)
	if _, err := openCurrentPlan(func() (*os.File, error) {
		if time.Now().Before(replaced) {
			return nil, errPlanReplaced
		}
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
}
