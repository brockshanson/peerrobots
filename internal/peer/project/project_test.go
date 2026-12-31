package project

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/filepattern"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

func put(t *testing.T, root, rel, text string) string {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func world(t *testing.T) (home, repo string) {
	t.Helper()
	home, err := seatfile.RealPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo = filepath.Join(home, "work", "repo")
	put(t, repo, "sub/a.go", "package a\n")
	git(t, repo, "init", "-q")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-qm", "x")
	return home, repo
}

func look(t *testing.T, home, dir string) View {
	t.Helper()
	p, err := Find(dir, home)
	if err != nil || p == nil {
		t.Fatalf("no project at %s: %v", dir, err)
	}
	v, err := Look(*p, filepath.Join(p.Dir, ".peerrobots"))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestFindOpensTheWholeCheckoutAndNeverTheHomeFolder(t *testing.T) {
	home, repo := world(t)
	want := Place{Dir: repo, Git: filepath.Join(repo, ".git")}
	for _, dir := range []string{repo, filepath.Join(repo, "sub")} {
		if p, err := Find(dir, home); err != nil || p == nil || *p != want {
			t.Errorf("%s gave %+v, %v", dir, p, err)
		}
	}
	tree := filepath.Join(home, "work", "tree")
	git(t, repo, "worktree", "add", "-q", tree)
	if p, err := Find(tree, home); err != nil || *p != (Place{Dir: tree, Git: want.Git}) {
		t.Errorf("a linked worktree gave %+v, %v", p, err)
	}
	plain := filepath.Join(home, "notes")
	put(t, plain, "n.txt", "n")
	for _, dir := range []string{home, filepath.Dir(home), string(filepath.Separator)} {
		if p, err := Find(dir, home); err != nil || p != nil {
			t.Errorf("%s gave %+v, %v", dir, p, err)
		}
	}
	for range 2 {
		if p, err := Find(plain, home); err != nil || *p != (Place{Dir: plain}) {
			t.Errorf("a folder without its own Git gave %+v, %v", p, err)
		}
		git(t, home, "init", "-q")
	}
}

func TestLookClosesCredentialsInTheProject(t *testing.T) {
	home, repo := world(t)
	closed := []string{
		".env", "sub/.env.local", ".envrc", "deploy/id_rsa", "deploy/prod.tfvars", ".aws", "certs/server.key",
		".npmrc", "keys/credentials.json", ".claude/settings.local.json", ".peerrobots",
	}
	open := []string{".env.example", "certs/public.pem", "web/.npmrc", "sub/services.json", "sub/a.go"}
	for rel, text := range map[string]string{
		"deploy/id_rsa": "k", ".aws/config": "k", "certs/server.key": "-----BEGIN PRIVATE KEY-----\n", ".npmrc": "//r/:_authToken=x\n",
		"keys/credentials.json": `{"private_key":"x"}`, ".peerrobots/envelopes/e.json": "{}", "certs/public.pem": "-----BEGIN CERTIFICATE-----\n",
		"web/.npmrc": "save-exact=true\n", "sub/services.json": "{}", "go.sum": "",
	} {
		put(t, repo, rel, text)
	}
	for _, rel := range []string{".env", "sub/.env.local", ".envrc", "deploy/prod.tfvars", ".claude/settings.local.json", ".env.example"} {
		put(t, repo, rel, "K=v\n")
	}
	for i := range maxInFolder + 1 {
		put(t, repo, "many/"+strings.Repeat("k", i+1)+".key", "PRIVATE KEY")
	}
	v := look(t, home, repo)
	for _, rel := range append(closed, "many") {
		if !slices.Contains(v.Hide, filepath.Join(repo, filepath.FromSlash(rel))) {
			t.Errorf("%s stays open", rel)
		}
	}
	for _, rel := range open {
		if slices.Contains(v.Hide, filepath.Join(repo, filepath.FromSlash(rel))) {
			t.Errorf("%s was closed", rel)
		}
	}
	if len(v.Hide) != len(closed)+1 || v.Git == "" || len(v.Notes) != 0 || !slices.Equal(v.GoSums, []string{filepath.Join(repo, "go.sum")}) {
		t.Errorf("%+v", v)
	}
}

func TestLookClosesTheFolderAboveANameThatASeatWouldMisread(t *testing.T) {
	home, repo := world(t)
	put(t, repo, "app/[id]/.env", "K=v")
	if v := look(t, home, repo); !slices.Contains(v.Hide, filepath.Join(repo, "app")) {
		t.Errorf("only %v is closed", v.Hide)
	}
	odd := filepath.Join(home, "work", "a[b]")
	put(t, odd, "x", "x")
	p, err := Find(odd, home)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Look(*p, ""); err == nil {
		t.Error("a project whose own path would be misread was opened")
	}
}

func TestLookClosesTheFileACredentialLinkNames(t *testing.T) {
	home, repo := world(t)
	target := put(t, repo, "config/real", "K=v")
	if err := os.Symlink(target, filepath.Join(repo, ".env")); err != nil {
		t.Skip("this account cannot make links: ", err)
	}
	if v := look(t, home, repo); !slices.Contains(v.Hide, target) {
		t.Errorf("the file behind .env stays open: %v", v.Hide)
	}
}

func TestLookClosesGitThatHoldsACredential(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(t *testing.T, repo string)
		closed bool
	}{
		"plain remotes": {func(t *testing.T, repo string) {
			git(t, repo, "remote", "add", "a", "git@github.com:o/r.git")
			git(t, repo, "remote", "add", "b", "https://org@dev.azure.com/org/p/_git/r")
			git(t, repo, "config", "credential.helper", "osxkeychain")
		}, false},
		"password in a remote": {func(t *testing.T, repo string) { git(t, repo, "remote", "add", "a", "https://u:pw@example.com/r") }, true},
		"token in a remote":    {func(t *testing.T, repo string) { git(t, repo, "remote", "add", "a", "https://ghp_abc@github.com/o/r") }, true},
		"extra header": {func(t *testing.T, repo string) {
			git(t, repo, "config", "http.https://github.com/.extraheader", "AUTHORIZATION: basic x")
		}, true},
		"a deleted .env": {func(t *testing.T, repo string) {
			put(t, repo, "sub/.env", "K=v")
			git(t, repo, "add", "-f", ".")
			git(t, repo, "commit", "-qm", "add")
			git(t, repo, "rm", "-q", "sub/.env")
			git(t, repo, "commit", "-qm", "remove")
		}, true},
		"an example file": {func(t *testing.T, repo string) {
			put(t, repo, ".env.example", "K=v")
			git(t, repo, "add", "-f", ".")
			git(t, repo, "commit", "-qm", "add")
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			home, repo := world(t)
			tc.change(t, repo)
			v := look(t, home, repo)
			hidden := slices.Contains(v.Hide, filepath.Join(repo, ".git"))
			if hidden != tc.closed || (v.Git == "") != tc.closed || (len(v.Notes) == 1) != tc.closed {
				t.Errorf("%+v", v)
			}
		})
	}
}

func TestLookClosesEveryOtherNameOfAHiddenFile(t *testing.T) {
	home, repo := world(t)
	key := put(t, home, ".ssh/id_x", "k")
	answer := put(t, repo, ".peerrobots/scratch/other/answer", "x")
	secret := put(t, repo, ".env", "K=v")
	inFolder := put(t, repo, ".aws/config", "k")
	source := put(t, repo, "sub/shared.go", "package a")
	nested := put(t, repo, "web/.peerrobots/e", "x")
	elsewhere := put(t, home, "store/lib.js", "x")
	twice := put(t, repo, "target/out", "x")
	link := func(from, rel string) string {
		t.Helper()
		to := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(from, to); err != nil {
			t.Skip("this folder cannot hold hard links: ", err)
		}
		return to
	}
	closed := []string{
		link(secret, "notes"), link(secret, "sub/config.go"), link(secret, "node_modules/x/index.js"), link(secret, ".git/notes"), link(nested, "sub/nested"),
		link(inFolder, "sub/aws"), link(answer, "sub/answer"), link(key, "sub/key"),
	}
	open := []string{source, link(source, "sub/other.go"), link(elsewhere, "web/lib.js"), link(elsewhere, "node_modules/lib/lib.js"), twice, link(twice, "target/out2")}
	p, err := Find(repo, home)
	if err != nil {
		t.Fatal(err)
	}
	v, err := Look(*p, filepath.Join(repo, ".peerrobots"), filepath.Join(home, ".ssh"), filepath.Join(home, "missing"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range closed {
		if !slices.Contains(v.Hide, path) {
			t.Errorf("%s holds a hidden file's text and stays open", path)
		}
	}
	for _, path := range open {
		if slices.Contains(v.Hide, path) {
			t.Errorf("%s was closed", path)
		}
	}
	was := identify
	t.Cleanup(func() { identify = was })
	identify = func(path string) (seatfile.FileID, uint64, error) {
		if path == source {
			return seatfile.FileID{}, 0, os.ErrPermission
		}
		return was(path)
	}
	if v := look(t, home, repo); !slices.Contains(v.Hide, source) {
		t.Error("a file that peer could not identify stays open")
	}
}

func TestLookLooksInsideFoldersThatAreEasyToSkip(t *testing.T) {
	home, repo := world(t)
	inner := filepath.Join(repo, "vendor", "inner")
	put(t, inner, "x", "x")
	git(t, inner, "init", "-q")
	git(t, inner, "remote", "add", "a", "https://u:pw@example.invalid/r")
	for _, rel := range []string{"sub/.peerrobots/engagements/x", "bare.git/config", "node_modules/a/.env", "node_modules/a/node_modules/b/id_rsa", "node_modules/a/index.js", "ignored/.env"} {
		put(t, repo, rel, "K=v")
	}
	put(t, repo, ".gitignore", "ignored\n")
	for i := range maxInPackages + 1 {
		put(t, repo, fmt.Sprintf("web/node_modules/p%d/.env", i), "K=v")
	}
	v := look(t, home, repo)
	want := []string{"bare.git", "ignored/.env", "node_modules/a/.env", "node_modules/a/node_modules/b/id_rsa", "sub/.peerrobots", "vendor/inner/.git", "web/node_modules"}
	var got []string
	for _, path := range v.Hide {
		rel, _ := filepath.Rel(repo, path)
		got = append(got, filepath.ToSlash(rel))
	}
	if !slices.Equal(got, want) || len(v.Notes) != 2 || v.Git == "" {
		t.Errorf("closed %v\nwant %v\nnotes %q", got, want, v.Notes)
	}
}

func TestLookChecksTheHistoryOfASubmodule(t *testing.T) {
	home, repo := world(t)
	other := filepath.Join(home, "other")
	put(t, other, ".env", "K=v")
	git(t, other, "init", "-q")
	git(t, other, "add", "-f", ".")
	git(t, other, "commit", "-qm", "x")
	git(t, repo, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", other, "part")
	if v := look(t, home, repo); v.Git != "" || !slices.Contains(v.Hide, filepath.Join(repo, ".git")) {
		t.Errorf("the history of a submodule that holds a .env file is open: %+v", v)
	}
}

func TestACredentialFarIntoAFileIsStillFound(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".npmrc")
	for text, want := range map[string]bool{
		strings.Repeat("# note\n", 40_000) + "//r/:_authToken=x\n": true,
		strings.Repeat("# note\n", 40_000):                         false,
		strings.Repeat("#", maxKeyBytes+1):                         true,
	} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := holdsSecret(file); got != want {
			t.Errorf("%d bytes: %v, want %v", len(text), got, want)
		}
	}
}

func TestLookClosesHistoryThatHoldsAHiddenFile(t *testing.T) {
	home, repo := world(t)
	secret := put(t, repo, "keys/Deploy.txt", "k")
	loose := put(t, repo, "loose.txt", "k")
	git(t, repo, "add", "keys")
	git(t, repo, "commit", "-qm", "add")
	git(t, repo, "rm", "-q", "-r", "keys")
	git(t, repo, "commit", "-qm", "remove")
	p, err := Find(repo, home)
	if err != nil {
		t.Fatal(err)
	}
	for path, closed := range map[string]bool{secret: true, filepath.Dir(secret): true, filepath.Join(repo, "keys", "deploy.TXT"): true,
		loose: false, filepath.Join(home, "elsewhere"): false, repo: false} {
		v, err := Look(*p, filepath.Join(p.Dir, ".peerrobots"), path)
		if err != nil || (v.Git == "") != closed || slices.Contains(v.Hide, filepath.Join(repo, ".git")) != closed {
			t.Errorf("%s: %+v %v", path, v, err)
		}
	}
	if path, err := Committed(filepath.Join(home, "missing"), []string{secret}); err == nil {
		t.Errorf("a repository Git cannot read gave %q", path)
	}
}

func patterns(t *testing.T, texts ...string) filepattern.List {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("patterns do not work on native Windows")
	}
	var l filepattern.List
	for _, text := range texts {
		p, err := filepattern.Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		l = append(l, p)
	}
	return l
}

func TestAPatternClosesItsFilesInTheProject(t *testing.T) {
	list := patterns(t, "*.crt", "vault*")
	home, repo := world(t)
	secret := put(t, repo, "sub/a.CRT", "k")
	closed := []string{secret, filepath.Dir(put(t, repo, "x/Vault-1/deep/file", "k")), put(t, repo, "node_modules/p/b.crt", "k")}
	closed[1] = filepath.Dir(closed[1])
	twin := filepath.Join(repo, "twin.txt")
	if err := os.Link(secret, twin); err == nil {
		closed = append(closed, twin)
	}
	p, err := Find(repo, home)
	if err != nil {
		t.Fatal(err)
	}
	v, err := LookHiding(*p, filepath.Join(repo, ".peerrobots"), list)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range closed {
		if !slices.ContainsFunc(v.Hide, func(h string) bool { return holds(h, path) }) {
			t.Errorf("%s stays open: %v", path, v.Hide)
		}
	}
	if v.Git == "" || slices.ContainsFunc(v.Hide, func(h string) bool { return holds(h, filepath.Join(repo, "sub/a.go")) }) || len(v.Patterns) != 2 {
		t.Errorf("closed too much: %+v", v)
	}
	if v := look(t, home, repo); slices.Contains(v.Hide, secret) {
		t.Error("a .crt file is closed without a pattern")
	}
}

func TestAPatternClosesHistoryThatHoldsItsFiles(t *testing.T) {
	patterns(t)
	gone := func(t *testing.T, repo, name string) {
		put(t, repo, name, "k")
		git(t, repo, "add", "-f", ".")
		git(t, repo, "commit", "-qm", "add")
		git(t, repo, "rm", "-q", "-r", name)
		git(t, repo, "commit", "-qm", "remove")
	}
	for name, tc := range map[string]struct {
		pattern string
		set     func(t *testing.T, home, repo string)
		closed  bool
	}{
		"nothing":               {"*.crt", func(t *testing.T, _, repo string) { put(t, repo, "new.crt", "k") }, false},
		"an old commit":         {"*.crt", func(t *testing.T, _, repo string) { gone(t, repo, "a/b/K.CRT") }, true},
		"a folder's name":       {"vault*", func(t *testing.T, _, repo string) { gone(t, repo, "a/Vault/readme") }, true},
		"a pattern's folder":    {"HOME/work/**/*.crt", func(t *testing.T, _, repo string) { gone(t, repo, "k.crt") }, true},
		"another folder":        {"HOME/other/**/*.crt", func(t *testing.T, _, repo string) { gone(t, repo, "k.crt") }, false},
		"a letter of two bytes": {"id_?", func(t *testing.T, _, repo string) { gone(t, repo, "id_é") }, true},
		"another branch": {"*.crt", func(t *testing.T, _, repo string) {
			git(t, repo, "checkout", "-q", "-b", "side")
			put(t, repo, "k.crt", "k")
			git(t, repo, "add", ".")
			git(t, repo, "commit", "-qm", "side")
			git(t, repo, "checkout", "-q", "-")
		}, true},
		// Git's ? is wider than the pattern's, so Git looks at both names and calls it a rename.
		"a renamed file": {"id_?", func(t *testing.T, _, repo string) {
			git(t, repo, "mv", "sub/a.go", "sub/id_ab")
			git(t, repo, "commit", "-qm", "an ordinary name")
			git(t, repo, "mv", "sub/id_ab", "sub/id_a")
			git(t, repo, "commit", "-qm", "rename")
			git(t, repo, "rm", "-q", "sub/id_a")
			git(t, repo, "commit", "-qm", "remove")
		}, true},
		"a staged file": {"*.crt", func(t *testing.T, _, repo string) {
			put(t, repo, "k.crt", "k")
			git(t, repo, "add", ".")
		}, true},
		"staged in another worktree": {"*.crt", func(t *testing.T, home, repo string) {
			other := filepath.Join(home, "second")
			git(t, repo, "worktree", "add", "-q", "--detach", other)
			put(t, other, "k.crt", "k")
			git(t, other, "add", ".")
		}, true},
		"a submodule": {"*.crt", func(t *testing.T, home, repo string) {
			other := filepath.Join(home, "other")
			put(t, other, "x", "x")
			git(t, other, "init", "-q")
			gone(t, other, "k.crt")
			git(t, repo, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", other, "part")
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			home, repo := world(t)
			tc.set(t, home, repo)
			p, err := Find(repo, home)
			if err != nil {
				t.Fatal(err)
			}
			v, err := LookHiding(*p, filepath.Join(repo, ".peerrobots"), patterns(t, strings.Replace(tc.pattern, "HOME", home, 1)))
			if err != nil || (v.Git == "") != tc.closed || slices.Contains(v.Hide, filepath.Join(repo, ".git")) != tc.closed {
				t.Errorf("git %q, notes %q, err %v; want closed=%t", v.Git, v.Notes, err, tc.closed)
			}
		})
	}
	if path, err := CommittedMatch(filepath.Join(t.TempDir(), "missing"), patterns(t, "*.crt")); err == nil {
		t.Errorf("a repository Git cannot read gave %q", path)
	}
}
