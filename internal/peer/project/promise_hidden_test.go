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
	"unicode/utf16"

	"github.com/peerrobots/peerrobots/internal/peer/filepattern"
)

func closes(v View, path string) bool {
	return slices.ContainsFunc(v.Hide, func(h string) bool { return holds(h, path) })
}

func addEnv(t *testing.T, repo string) {
	t.Helper()
	put(t, repo, ".env", "K=v")
	git(t, repo, "add", "-f", ".env")
}

func commitEnvH(t *testing.T, repo string, args ...string) {
	t.Helper()
	addEnv(t, repo)
	git(t, repo, append([]string{"commit", "-qm", "env"}, args...)...)
}

func TestPromiseCommittedEnvIsFoundWhateverTheUsersGitSettings(t *testing.T) {
	for name, set := range map[string]func(t *testing.T, home, repo string){
		"control": func(t *testing.T, _, repo string) { commitEnvH(t, repo) },
		"log.showSignature and a signed commit": func(t *testing.T, home, repo string) {
			program := put(t, home, "gpg", "#!/bin/sh\ncase \"$*\" in *--verify*) echo '[GNUPG:] GOODSIG 1 me'; echo 'gpg: Good signature from me' >&2;;\n*) cat >/dev/null; echo '[GNUPG:] SIG_CREATED x' >&2; printf -- '-----BEGIN PGP SIGNATURE-----\\nabc\\n-----END PGP SIGNATURE-----\\n';; esac\n")
			if err := os.Chmod(program, 0o700); err != nil {
				t.Fatal(err)
			}
			put(t, home, ".gitconfig", "[log]\n showSignature = true\n[gpg]\n program = "+filepath.ToSlash(program)+"\n")
			t.Setenv("HOME", home)
			commitEnvH(t, repo, "-S")
		},
		"log.showRoot=false": func(t *testing.T, _, repo string) {
			git(t, repo, "config", "log.showRoot", "false")
			git(t, repo, "checkout", "-q", "--orphan", "first")
			commitEnvH(t, repo)
		},
		"diff.renames=copies": func(t *testing.T, _, repo string) {
			git(t, repo, "config", "diff.renames", "copies")
			body := strings.Repeat("SETTING=\n", 30)
			put(t, repo, ".env.example", body)
			git(t, repo, "add", ".")
			git(t, repo, "commit", "-qm", "example")
			put(t, repo, ".env.example", body+"NEW=\n")
			put(t, repo, ".env", body+"NEW=secret\n")
			git(t, repo, "add", "-f", ".")
			git(t, repo, "commit", "-qm", "both")
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, repo := world(t)
			set(t, home, repo)
			git(t, repo, "rm", "-q", ".env")
			git(t, repo, "commit", "-q", "--allow-empty", "-m", "gone")
			if v := look(t, home, repo); !closes(v, filepath.Join(repo, ".git")) {
				t.Error("a commit on a branch holds .env and .git stays open")
			}
		})
	}
}

func TestPromiseStagedEnvStaysClosed(t *testing.T) {
	home, repo := world(t)
	addEnv(t, repo)
	if v := look(t, home, repo); !closes(v, filepath.Join(repo, ".git")) {
		t.Error("git show :.env reads the closed file: .git stays open")
	}
}

func TestPromiseGitFolderIsCheckedWhenGitDoesNotNameACheckout(t *testing.T) {
	const url = "https://u:pw@example.invalid/r"
	t.Run("another owner", func(t *testing.T) {
		home, repo := world(t)
		git(t, repo, "remote", "add", "origin", url)
		t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
		if v := look(t, home, repo); !closes(v, filepath.Join(repo, ".git", "config")) {
			t.Errorf(".git/config holds a password and stays open, notes %q", v.Notes)
		}
	})
	t.Run("folder of worktrees around .bare", func(t *testing.T) {
		home, repo := world(t)
		commitEnvH(t, repo)
		hub := filepath.Join(home, "work", "hub")
		git(t, repo, "clone", "-q", "--bare", repo, filepath.Join(hub, ".bare"))
		put(t, hub, ".git", "gitdir: ./.bare\n")
		git(t, hub, "remote", "set-url", "origin", url)
		if v := look(t, home, hub); !closes(v, filepath.Join(hub, ".bare", "config")) {
			t.Errorf(".bare holds a password and a committed .env and stays open, notes %q", v.Notes)
		}
	})
}

func TestPromiseNestedBareRepositoryIsClosed(t *testing.T) {
	home, repo := world(t)
	git(t, repo, "clone", "-q", "--bare", repo, filepath.Join(repo, "mirror"))
	if v := look(t, home, repo); !closes(v, filepath.Join(repo, "mirror", "config")) {
		t.Error("the history of a separate repository inside the project stays open")
	}
}

func TestPromiseGitSettingsThatHoldAPasswordCloseGit(t *testing.T) {
	for name, set := range map[string]func(t *testing.T, repo string){
		"ssh URL":  func(t *testing.T, repo string) { git(t, repo, "remote", "add", "a", "ssh://u:pw@example.invalid/r") },
		"smtpPass": func(t *testing.T, repo string) { git(t, repo, "config", "sendemail.smtpPass", "hunter2") },
		"included file": func(t *testing.T, repo string) {
			git(t, repo, "config", "include.path", "auth.inc")
			put(t, repo, ".git/auth.inc", "[http]\n extraheader = AUTHORIZATION: basic x\n")
		},
		"credential store in .git": func(t *testing.T, repo string) {
			git(t, repo, "config", "credential.helper", "store --file=.git/credentials")
			put(t, repo, ".git/credentials", "https://u:pw@example.invalid\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, repo := world(t)
			set(t, repo)
			if v := look(t, home, repo); !closes(v, filepath.Join(repo, ".git")) {
				t.Error(".git stays open")
			}
		})
	}
}

func TestPromiseFilesThatHoldAKeyPasswordOrTokenAreClosed(t *testing.T) {
	utf16le := func(s string) string {
		out := []byte{0xff, 0xfe}
		for _, u := range utf16.Encode([]rune(s)) {
			out = append(out, byte(u), byte(u>>8))
		}
		return string(out)
	}
	home, repo := world(t)
	files := map[string]string{
		"rails/config/master.key": "0123456789abcdef0123456789abcdef", "der/tls.key": "\x30\x82\x04\xa4\x02\x01\x00", "age/age.key": "AGE-SECRET-KEY-1ABC",
		"c1/credentials.json": `{"password":"x"}`, "c2/credentials.json": `{"token":"x"}`, "c3/credentials.json": `{"api_key":"x"}`,
		"c4/credentials.json": `{"SecretAccessKey":"x"}`, "c5/credentials.json": `{"refresh_token":"x"}`,
		"y/.yarnrc.yml": "npmAuthIdent: \"user:pw\"\n", "p/pip.conf": "[global]\nindex-url = https://TOKEN@host.invalid/simple\n",
		"n1/nuget.config": utf16le(`<add key="ClearTextPassword" value="x"/>`), "n2/nuget.config": `<add key="Password" value="ENC"/>`,
		"n3/.npmrc": utf16le("//r/:_authToken=x"), "s/payment-service.json": `{"client_secret":"x"}`,
	}
	for rel, text := range files {
		put(t, repo, rel, text)
	}
	v := look(t, home, repo)
	for rel := range files {
		if !closes(v, filepath.Join(repo, rel)) {
			t.Errorf("%s stays open", rel)
		}
	}
}

func TestPromiseTerraformFilesAndLinkedFoldersAreClosedByName(t *testing.T) {
	home, repo := world(t)
	names := []string{"terraform.tfvars.json", "x.auto.tfvars.json", "terraform.tfstate.1700000000.backup", "prod.tfstate"}
	for _, rel := range names {
		put(t, repo, rel, "{}")
	}
	names = append(names, "dot/aws/credentials")
	put(t, repo, "dot/aws/credentials", "k")
	if err := os.Symlink("dot/aws", filepath.Join(repo, ".aws")); err != nil {
		t.Skip(err)
	}
	v := look(t, home, repo)
	for _, rel := range names {
		if !closes(v, filepath.Join(repo, rel)) {
			t.Errorf("%s stays open", rel)
		}
	}
}

func TestPromiseAnOddNameAtTheTopStopsTheAskWithAReason(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows can't hold this name")
	}
	top := t.TempDir()
	dir := filepath.Join(top, "caf\xe9")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Skipf("this disk refuses the name: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("TOKEN=made-up"), 0o600); err != nil {
		t.Fatal(err)
	}
	place, err := Find(top, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if view, err := Look(*place, filepath.Join(top, ".peerrobots")); err == nil || !strings.Contains(err.Error(), "rename it") {
		t.Errorf("%+v, %v", view.Hide, err)
	}
}

func TestPromiseGitStaysClosedWhereverACredentialSits(t *testing.T) {
	submodule := func(t *testing.T, home, repo string) string {
		other := filepath.Join(home, "other")
		git(t, home, "clone", "-q", repo, other)
		git(t, repo, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", other, "part")
		return filepath.Join(repo, "part")
	}
	linked := func(t *testing.T, home, repo string) string {
		git(t, repo, "worktree", "add", "-q", filepath.Join(home, "tree"))
		return filepath.Join(home, "tree")
	}
	store := "https://me:FAKE@example.invalid\n"
	for name, set := range map[string]func(t *testing.T, home, repo string) string{
		"a tracked file in a credential folder": func(t *testing.T, _, repo string) string {
			put(t, repo, ".aws/credentials", "k")
			git(t, repo, "add", "-f", ".")
			return repo
		},
		"many tracked keys in one folder": func(t *testing.T, _, repo string) string {
			for i := range 21 {
				put(t, repo, fmt.Sprintf("k/%d.key", i), "made-up")
			}
			git(t, repo, "add", "-f", ".")
			return repo
		},
		"a staged file, asked from a submodule's folder": func(t *testing.T, home, repo string) string {
			dir := submodule(t, home, repo)
			put(t, dir, ".env", "K=v")
			git(t, dir, "add", "-f", ".env")
			t.Chdir(filepath.Join(dir, "sub"))
			return filepath.Join(dir, "sub")
		},
		"a committed file, asked from a submodule's folder with diff.relative": func(t *testing.T, home, repo string) string {
			dir := submodule(t, home, repo)
			commitEnv(t, dir)
			git(t, dir, "config", "diff.relative", "true")
			t.Chdir(filepath.Join(dir, "sub"))
			return filepath.Join(dir, "sub")
		},
		"a store in a linked worktree's folder": func(t *testing.T, home, repo string) string {
			dir := linked(t, home, repo)
			put(t, repo, ".git/worktrees/tree/credentials", store)
			return dir
		},
		"a file that a worktree's settings include from elsewhere": func(t *testing.T, home, repo string) string {
			dir := linked(t, home, repo)
			git(t, repo, "config", "extensions.worktreeConfig", "true")
			git(t, dir, "config", "--worktree", "include.path", put(t, home, "auth.inc", "[http]\n extraheader = AUTHORIZATION: basic x\n"))
			return dir
		},
		"a store in a folder of .git": func(t *testing.T, _, repo string) string {
			put(t, repo, ".git/private/credentials", store)
			return repo
		},
		"a store behind thousands of logs": func(t *testing.T, _, repo string) string {
			for i := range 2100 {
				put(t, repo, fmt.Sprintf(".git/logs/refs/heads/b%d", i), "")
			}
			put(t, repo, ".git/private/credentials", store)
			return repo
		},
		"a store among the hooks": func(t *testing.T, _, repo string) string {
			put(t, repo, ".git/hooks/credentials", store)
			return repo
		},
		"a big store": func(t *testing.T, _, repo string) string {
			put(t, repo, ".git/credentials", strings.Repeat("#\n", 600000)+store)
			return repo
		},
		"an address that git pull logged": func(t *testing.T, _, repo string) string {
			put(t, repo, ".git/logs/refs/heads/x", strings.Repeat("0", 40)+" "+strings.Repeat("0", 40)+" t <t@x> 1700000000 +0000\tpull https://"+strings.Repeat("a", 40)+"@example.invalid/r: Fast-forward\n")
			return repo
		},
		"a graft that hides the commit": func(t *testing.T, _, repo string) string {
			commitEnv(t, repo)
			if err := os.RemoveAll(filepath.Join(repo, ".git", "logs")); err != nil {
				t.Fatal(err)
			}
			head, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
			if err != nil {
				t.Fatal(err)
			}
			put(t, repo, ".git/info/grafts", string(head))
			return repo
		},
		"a replaced commit": func(t *testing.T, _, repo string) string {
			commitEnv(t, repo)
			git(t, repo, "replace", "--graft", "HEAD")
			if err := os.RemoveAll(filepath.Join(repo, ".git", "logs")); err != nil {
				t.Fatal(err)
			}
			return repo
		},
		"a commit that only the log of old positions names": func(t *testing.T, _, repo string) string {
			commitEnv(t, repo)
			git(t, repo, "reset", "-q", "--hard", "HEAD~2")
			return repo
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, repo := world(t)
			dir := set(t, home, repo)
			if v := look(t, home, dir); v.Git != "" {
				t.Errorf(".git stays open: %q", v.Notes)
			}
		})
	}
}

func TestPromiseAHiddenFileIsFoundInCommitsThatNoBranchHolds(t *testing.T) {
	_, repo := world(t)
	hidden := put(t, repo, "notes.txt", "x")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-qm", "x")
	git(t, repo, "reset", "-q", "--hard", "HEAD~1")
	pattern, err := filepattern.Parse("note*.txt")
	if err != nil {
		t.Fatal(err)
	}
	if path, err := Committed(filepath.Join(repo, ".git"), []string{hidden}); path == "" || err != nil {
		t.Errorf("by path: %q, %v", path, err)
	}
	if path, err := CommittedMatch(filepath.Join(repo, ".git"), filepattern.List{pattern}); path == "" || err != nil {
		t.Errorf("by pattern: %q, %v", path, err)
	}
}

func TestPromiseOrdinaryRepositoriesKeepTheirHistory(t *testing.T) {
	for name, set := range map[string]func(t *testing.T, home, repo string) string{
		"a setting that ends in pass": func(t *testing.T, _, repo string) string {
			git(t, repo, "config", "review.bypass", "true")
			return repo
		},
		"a translation": func(t *testing.T, _, repo string) string {
			put(t, repo, "i18n/customer-service.json", `{"password": "Password"}`)
			git(t, repo, "add", ".")
			return repo
		},
		"a Keynote file": func(t *testing.T, _, repo string) string {
			put(t, repo, "talk.key", zipped(t, "Index/Document.iwa", "x"))
			git(t, repo, "add", ".")
			return repo
		},
		"peer's own folder, tracked": func(t *testing.T, _, repo string) string {
			put(t, repo, ".peerrobots/notes.md", "x")
			git(t, repo, "add", "-f", ".")
			return repo
		},
		"a bare repository among the test files": func(t *testing.T, _, repo string) string {
			put(t, repo, "testdata/x.git/HEAD", "ref: refs/heads/main\n")
			put(t, repo, "testdata/x.git/objects/a", "x")
			git(t, repo, "add", "-f", ".")
			return repo
		},
		"a rebase that stopped": func(t *testing.T, _, repo string) string {
			put(t, repo, ".git/rebase-merge/patch", "+url = postgres://user:password@localhost\n")
			return repo
		},
		"a checkout inside .git": func(t *testing.T, _, repo string) string {
			git(t, repo, "worktree", "add", "-q", filepath.Join(repo, ".git", "trees", "x"))
			put(t, repo, ".git/trees/x/db.go", "// postgres://user:password@localhost\n")
			return repo
		},
		"a subject with an example address": func(t *testing.T, _, repo string) string {
			git(t, repo, "commit", "-q", "--allow-empty", "-m", "use postgres://user:password@localhost")
			if err := os.Remove(filepath.Join(repo, ".git", "COMMIT_EDITMSG")); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			return repo
		},
		"files that Git writes": func(t *testing.T, _, repo string) string {
			put(t, repo, ".git/FETCH_HEAD", "abc\t\tbranch 'main' of https://example.invalid/r\n")
			put(t, repo, ".git/COMMIT_EDITMSG", "set token = x\n")
			return repo
		},
		"a linked worktree": func(t *testing.T, home, repo string) string {
			git(t, repo, "worktree", "add", "-q", filepath.Join(home, "tree"))
			return filepath.Join(home, "tree")
		},
		"a separate Git folder that names its checkout": func(t *testing.T, home, repo string) string {
			dir := filepath.Join(home, "sep")
			git(t, home, "clone", "-q", "--separate-git-dir", filepath.Join(home, "store.git"), repo, dir)
			git(t, dir, "config", "core.worktree", dir)
			return dir
		},
		"a moved worktree after git worktree repair": func(t *testing.T, home, repo string) string {
			dir := filepath.Join(home, "tree")
			git(t, repo, "worktree", "add", "-q", dir)
			if err := os.Rename(dir, dir+"2"); err != nil {
				t.Fatal(err)
			}
			git(t, dir+"2", "worktree", "repair")
			return dir + "2"
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, repo := world(t)
			dir := set(t, home, repo)
			if v := look(t, home, dir); v.Git == "" {
				t.Errorf("the history is closed: %q", v.Notes)
			}
		})
	}
}
