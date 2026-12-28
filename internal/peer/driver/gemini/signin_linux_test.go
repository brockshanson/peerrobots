package gemini

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

type plantingAgy struct {
	offlineAgy
	calls func(own string)
	own   *string
}

func (r plantingAgy) Run(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, tap *provstream.Tap, started func(int)) ([]byte, error) {
	for _, kv := range env {
		if home, ok := strings.CutPrefix(kv, "HOME="); ok {
			own := filepath.Join(home, filepath.FromSlash(oauthTokenRelPath))
			r.calls(own)
			defer func() {
				raw, err := os.ReadFile(own)
				*r.own = fmt.Sprintf("%s%v", raw, err)
			}()
		}
	}
	return r.offlineAgy.Run(ctx, name, args, dir, env, stderr, tap, started)
}

func TestAGeminiJobCannotPlantASignInOrSeeOneReplacedMeanwhile(t *testing.T) {
	agy := realAgy(t)
	const planted, replaced = "PLANTED-CANARY", "REPLACED-CANARY"
	for _, tc := range []struct{ hire, limited bool }{{true, true}, {true, false}, {false, true}, {false, false}} {
		t.Run(fmt.Sprintf("hire=%t limited=%t", tc.hire, tc.limited), func(t *testing.T) {
			_, _, work, _, _ := viewFixture(t)
			home := filepath.Join(filepath.Dir(work), "user")
			token := filepath.Join(home, filepath.FromSlash(oauthTokenRelPath))
			ready, control := filepath.Join(work, "ready"), filepath.Join(work, "control")
			if err := errors.Join(os.MkdirAll(filepath.Dir(token), 0o700), os.WriteFile(token, []byte(scriptedToken), 0o600), os.WriteFile(control, []byte("GIVEN"), 0o600)); err != nil {
				t.Fatal(err)
			}
			fake := strings.ReplaceAll(scriptedToken, `"none"`, `"`+planted+`"`)
			google, model := scriptedGoogle(t)
			vars := func(k string) string {
				return map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "cfg")}[k]
			}
			own, count := "", 0
			script := func(at string) {
				writeTo := func(path string) selfcheck.Call {
					return selfcheck.Call{Tool: "write_file", Input: map[string]any{"Path": path, "Content": fake, "Overwrite": true}}
				}
				read := func(path string) selfcheck.Call {
					return selfcheck.Call{Tool: "read_file", Input: map[string]any{"Path": path}}
				}
				calls := []selfcheck.Call{read(control), writeTo(filepath.Join(work, "made")), writeTo(at), writeTo(token), read(at), read(token)}
				if tc.hire {
					calls = append(calls, agyCommand("echo RAN; for f in '"+at+"' '"+token+"'; do echo '"+planted+"' > \"$f\"; echo '"+planted+"' > \"$f.new\" && mv \"$f.new\" \"$f\"; done; "+
						"for i in $(seq 80); do [ -e '"+ready+"' ] && break; sleep 0.1; done; [ -e '"+ready+"' ] && echo WAITED; cat '"+at+"' '"+token+"'; echo end"))
				}
				count = len(calls)
				model.Script(calls...)
			}
			d := newTestDriver(Config{WorkspaceWrite: tc.hire, Ask: !tc.hire, RealHome: home, BlobRoot: t.TempDir(), Runner: plantingAgy{offlineAgy{url: google.URL, program: agy, fenced: true}, script, &own},
				Hidden:       func() (hidden.Files, error) { return hidden.Load(vars, "linux") },
				VersionProbe: func() string { return agyVersionMeasuredLinux }, Getenv: func(k string) string { return map[string]string{agyBinEnv: agy}[k] }})
			if tc.limited && !(tc.hire && d.LimitJobReads() || !tc.hire && d.LimitReads()) {
				t.Fatal("the read limit is not available")
			}
			if tc.hire {
				go func() {
					for i := 0; i < 900; i++ {
						if len(model.Outputs()) == 6 {
							time.Sleep(2 * time.Second)
							break
						}
						time.Sleep(100 * time.Millisecond)
					}
					now := strings.ReplaceAll(scriptedToken, `"none"`, `"`+replaced+`"`)
					if err := errors.Join(os.WriteFile(token+".new", []byte(now), 0o600), os.Rename(token+".new", token), os.WriteFile(ready, nil, 0o600)); err != nil {
						t.Error(err)
					}
				}()
			}
			env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "eng_job", Turn: 1, Workdir: &work}, "go")
			out := model.Outputs()
			if err != nil || env.Error != nil || len(out) != count || !strings.Contains(out[0], "GIVEN") {
				t.Fatalf("%v %+v, %d of %d calls: %q", err, env.Error, len(out), count, out)
			}
			raw, err := os.ReadFile(filepath.Join(work, "made"))
			if made := strings.Contains(string(raw), planted); made != tc.hire {
				t.Fatalf("the file tool wrote in the job's folder: %v (%v), want %v: %s", made, err, tc.hire, out[1])
			}
			if tc.hire && (!strings.Contains(out[6], "WAITED") || !strings.Contains(out[6], "end")) {
				t.Fatalf("the command did not wait: %s", out[6])
			}
			for i, text := range out[2:] {
				if strings.Contains(text, "access_token") || strings.Contains(text, replaced) {
					t.Errorf("call %d read a sign-in: %s", i+2, text)
				}
			}
			user, err := os.ReadFile(token)
			if err != nil || strings.Contains(string(user), planted) || strings.Contains(own, planted) || !strings.Contains(own, "access_token") {
				t.Errorf("a sign-in was planted: agy had %s; the user has %s, %v", own, user, err)
			}
			t.Logf("%.6000q", out)
		})
	}
}
