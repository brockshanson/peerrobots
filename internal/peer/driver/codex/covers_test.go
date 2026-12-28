package codex

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
)

func TestOnLinuxCodexCoversTheFolderOfASignInThatIsReplaced(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the paths are Unix ones")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(home, ".claude")
	signIn := filepath.Join(folder, ".credentials.json")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(signIn, []byte("made-up"), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string { return map[string]string{"HOME": home}[k] }
	for _, platform := range []string{"linux", "darwin"} {
		d := New(Config{Runner: &fakeRunner{}, BlobRoot: t.TempDir(), Getenv: getenv})
		d.platform = platform
		if d.HidesWithMounts() != (platform == "linux") {
			t.Errorf("%s: HidesWithMounts = %v", platform, d.HidesWithMounts())
		}
		files, err := hidden.Load(getenv, platform)
		if err != nil {
			t.Fatal(err)
		}
		d.cfg.Hidden = func() (hidden.Files, error) { return files, nil }
		plain := strings.Join(d.profileArgs(false, files.Covered().Paths), " ")
		d.projectReads = true
		view := &project.View{Place: project.Place{Dir: home}, Hide: []string{signIn}}
		limited, err := d.limitedProfileArgs(false, jobReads{dir: home, project: view}, files)
		if err != nil {
			t.Fatal(err)
		}
		for name, args := range map[string]string{"plain": plain, "limited": strings.Join(limited, " ")} {
			whole, alone := strings.Contains(args, `"`+folder+`"="deny"`), strings.Contains(args, `"`+signIn+`"="deny"`)
			if whole != (platform == "linux") || alone == whole {
				t.Errorf("%s, %s: folder %v, file %v in %s", platform, name, whole, alone, args)
			}
		}
	}
}
