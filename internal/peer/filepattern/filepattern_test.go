package filepattern

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func parse(t *testing.T, texts ...string) List {
	t.Helper()
	var l List
	for _, text := range texts {
		p, err := Parse(text)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		l = append(l, p)
	}
	return l
}

func put(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte("x"), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
}

func realTemp(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("patterns do not work on native Windows")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAPatternPeerCannotKeepIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("patterns do not work on native Windows")
	}
	for text, want := range map[string]string{
		"keys/*.pem":      "must be a name alone",
		"**/*.pem":        "must be a name alone",
		"/srv//*.pem/":    "empty",
		"/srv/*/../k":     "empty",
		"/srv/a**/k":      "stands alone",
		"*.{pem,key}":     "do not support",
		"[ab]*.pem":       "do not support",
		"!*.pem":          "do not support",
		`*.p\em`:          "do not support",
		"*.clé":           "plain ASCII",
		"*":               "hide everything",
		"/srv/**":         "hide everything",
		"/srv/*.*":        "hide everything",
		"/srv/plain/file": "has no",
	} {
		if p, err := Parse(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %+v %v, want an error with %q", text, p, err, want)
		}
	}
}

func TestUnderCoversEveryPlaceAPatternNames(t *testing.T) {
	root := realTemp(t)
	for _, tc := range []struct {
		pattern, dir, rel string
		want              bool
	}{
		{"*.pem", root, "k.pem", true},
		{"*.pem", root, "a/b/K.PEM", true},
		{"*.PEM", root, "a/k.pem", true},
		{"*.pem", root, "certs.pem/inner/readme", true},
		{"*.pem", root, "k.pem.txt", false},
		{"*.pem", root, ".pem", true},
		{"id_?", root, "id_a", true},
		{"id_?", root, "id_é", true},
		{"id_?", root, "id_ab", false},
		{root + "/**/*.pem", root, "k.pem", true},
		{root + "/**/*.pem", root, "a/b/k.pem", true},
		{root + "/**/*.pem", root + "/a/b", "k.pem", true},
		{root + "/a/**/k?", root, "a/x/y/k1/file", true},
		{root + "/a/**/k?", root, "b/x/k1", false},
		{root + "/*/keys", root, "one/keys/id", true},
		{root + "/*/keys", root, "one/two/keys/id", false},
		{root + "/*/keys", root + "/one", "keys", true},
		{root + "/*/keys", root + "/one/keys", "id", true},
		{root + "/deep/er/*.pem", root, "deep/er/k.pem", true},
		{root + "/deep/er/*.pem", root, "deep/k.pem", false},
		{root + "/deep/*.pem", root + "/other", "k.pem", false},
		{root + "/Deep/*.pem", root, "deep/k.pem", true},
		{root + "/Deep/*.pem", root + "/deep", "k.pem", true},
	} {
		if _, got := parse(t, tc.pattern).Under(tc.dir, tc.rel); got != tc.want {
			t.Errorf("%s in %s: %s hidden=%t, want %t", tc.pattern, tc.dir, tc.rel, got, tc.want)
		}
	}
	odd := root + "/a[b] (c)"
	if _, got := parse(t, odd+"/*.pem").Under(root, "a[b] (c)/k.pem"); !got {
		t.Error("a folder whose own name holds a bracket lost its pattern")
	}
	if _, got := parse(t, odd+"/*.pem").Under(root, "ab (c)/k.pem"); got {
		t.Error("a bracket in a folder's name was read as a pattern")
	}
}

func TestFindIgnoresLetterCaseInTheFoldersToo(t *testing.T) {
	root := realTemp(t)
	put(t, root+"/Work/Keys/a.pem", root+"/store/b.pem")
	if err := os.Symlink(root+"/store", root+"/Work/Linked"); err != nil {
		t.Fatal(err)
	}
	for pattern, want := range map[string]string{"/work/keys/*.PEM": "/Work/Keys/a.pem", "/WORK/linked/*.pem": "/store/b.pem"} {
		l := parse(t, root+pattern)
		found, err := l[0].Find()
		if err != nil || !slices.ContainsFunc(found, func(at string) bool {
			real, err := filepath.EvalSymlinks(at)
			return err == nil && strings.EqualFold(real, root+want)
		}) {
			t.Errorf("%s: %q, %v", pattern, found, err)
		}
		if _, hidden := l.Under(root, want[1:]); !hidden {
			t.Errorf("%s does not hide %s", pattern, want)
		}
	}
}

func TestFindFollowsLinksAndEndsOnALoop(t *testing.T) {
	root := realTemp(t)
	put(t, root+"/work/a.pem", root+"/work/x/y/B.Pem", root+"/work/x/plain.txt", root+"/work/keys.pem/inner", root+"/store/far.pem", root+"/work/.git/c.pem")
	for from, to := range map[string]string{root + "/work/loop": root + "/work", root + "/work/linked": root + "/store", root + "/way": root + "/work"} {
		if err := os.Symlink(to, from); err != nil {
			t.Fatal(err)
		}
	}
	p := parse(t, root+"/way/**/*.pem")[0]
	found, err := p.Find()
	if err != nil {
		t.Fatal(err)
	}
	var real []string
	for _, path := range found {
		if strings.Contains(path, "/loop/") {
			t.Errorf("went round the loop to %s", path)
		}
		at, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal(err)
		}
		real = append(real, strings.TrimPrefix(at, root))
	}
	slices.Sort(real)
	if want := []string{"/store/far.pem", "/work/.git/c.pem", "/work/a.pem", "/work/keys.pem", "/work/x/y/B.Pem"}; !slices.Equal(slices.Compact(real), want) {
		t.Errorf("found %v, want %v", real, want)
	}
	if found, err := parse(t, root+"/missing/**/*.pem")[0].Find(); err != nil || len(found) != 0 {
		t.Errorf("a folder that does not exist: %v %v", found, err)
	}
	if found, err := parse(t, "*.pem")[0].Find(); err != nil || found != nil {
		t.Errorf("a name alone was looked up everywhere: %v %v", found, err)
	}
}

func TestTooManyMatchesAreAnError(t *testing.T) {
	root := realTemp(t)
	for i := range MaxFound {
		put(t, fmt.Sprintf("%s/%d.pem", root, i))
	}
	p := parse(t, root+"/*.pem")[0]
	if found, err := p.Find(); err != nil || len(found) != MaxFound {
		t.Fatalf("%d files: %v", len(found), err)
	}
	put(t, root+"/more.pem")
	if found, err := p.Find(); err == nil || found != nil || !strings.Contains(err.Error(), "hide the folder") {
		t.Errorf("one more: %d files, %v", len(found), err)
	}
}

func TestInLooksThroughAJobsFolder(t *testing.T) {
	root := realTemp(t)
	job := root + "/job"
	put(t, job+"/.git/k.pem", job+"/a/plain")
	names := parse(t, "*.pem", root+"/job/**/*.key")
	if found, err := names.In(job); err != nil || found != "" {
		t.Errorf("Git's own folder counted: %q %v", found, err)
	}
	if err := os.Symlink(job, root+"/link"); err != nil {
		t.Fatal(err)
	}
	put(t, job+"/a/x.KEY")
	for _, dir := range []string{job, root + "/link/a"} {
		if found, err := names.In(dir); err != nil || !strings.HasSuffix(found, "/x.KEY") {
			t.Errorf("%s: %q %v", dir, found, err)
		}
	}
	if found, err := names.In(root + "/missing"); err != nil || found != "" {
		t.Errorf("a folder that is gone: %q %v", found, err)
	}
}
