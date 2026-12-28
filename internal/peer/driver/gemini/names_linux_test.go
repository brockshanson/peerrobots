package gemini

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
)

func TestAHiddenFolderWithAnUnusualNameIsClosedToAgyOnLinux(t *testing.T) {
	agy := realAgy(t)
	for _, limited := range []bool{true, false} {
		t.Run(fmt.Sprintf("limited=%t", limited), func(t *testing.T) {
			_, _, work, _, _ := viewFixture(t)
			names, files, calls := plantUnusual(t, work)
			google, model := scriptedGoogle(t, calls...)
			d := newTestDriver(Config{WorkspaceWrite: true, RealHome: filepath.Join(filepath.Dir(work), "user"), BlobRoot: t.TempDir(),
				Runner: offlineAgy{url: google.URL, program: agy, fenced: true}, Hidden: func() (hidden.Files, error) { return files, nil },
				VersionProbe: func() string { return agyVersionMeasuredLinux }, Getenv: func(k string) string { return map[string]string{agyBinEnv: agy}[k] }})
			if limited && !d.LimitJobReads() {
				t.Fatal("the read limit is not available")
			}
			env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "eng_job", Turn: 1, Workdir: &work}, "go")
			if err != nil || env.Error != nil {
				t.Fatalf("%v %+v", err, env.Error)
			}
			checkUnusual(t, names, model.Outputs())
			files.Paths = append(files.Paths, filepath.Join(work, "d*e"))
			env, _ = d.Invoke(context.Background(), &driver.Engagement{EngagementID: "eng_star", Turn: 1, Workdir: &work}, "go")
			if env.Error == nil || !strings.Contains(env.Error.Message, "d*e") {
				t.Errorf("started with a name that agy's sandbox leaves open: %+v", env.Error)
			}
		})
	}
}
