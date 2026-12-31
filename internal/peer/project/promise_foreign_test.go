package project

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/asn1"
	"errors"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

var lfsFile = "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("0a", 32) + "\nsize 9\n"

const madeUpKey = "-----BEGIN PRIVATE KEY-----\nTUFERSBVUA==\n-----END PRIVATE KEY-----\n"

func zipped(t *testing.T, files ...string) string {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for i := 0; i < len(files); i += 2 {
		f, err := w.CreateHeader(&zip.FileHeader{Name: files[i], Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(files[i+1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestPromiseOnlyARealKeynoteFileStaysOpen(t *testing.T) {
	home, repo := world(t)
	large := strings.Repeat("x", maxKeyBytes+1)
	for rel, c := range map[string]struct {
		text   string
		closed bool
	}{
		"a/server.key":           {"PK\x03\x04" + madeUpKey, true},
		"b/server.key":           {zipped(t, "server.pem", madeUpKey), true},
		"c/server.key":           {zipped(t, "notes.txt", "x"), true},
		"d/talk.key":             {zipped(t, "Index/Document.iwa", "x", "notes.txt", madeUpKey), true},
		"m/talk.key":             {lfsFile + "x", true},
		"n/service-account.json": {"version https://git-lfs.github.com/spec/v1\n{\"token\": \"x\"}\n", true},
		"o/server.der":           {binaryKeyFile("private"), true},
		"p/server.der":           {binaryKeyFile("encrypted"), true},
		"q/server.der":           {binaryKeyFile("certificate"), false},
		"r/server.der":           {binaryKeyFile("public"), false},
		"s/auth.p8":              {madeUpKey, true},
		"t/auth.p8":              {binaryKeyFile("private"), true},
		"o/server.pem":           {binaryKeyFile("private"), true},
		"p/server.pem":           {binaryKeyFile("encrypted"), true},
		"q/server.pem":           {binaryKeyFile("public"), false},
		"r/server.pem":           {binaryKeyFile("certificate"), false},
		"k/talk.key":             {zipped(t, "Index/Document.iwa", "x", "n", strings.Join(strings.Split(madeUpKey, ""), "\x00")), true},
		"l/server.key":           {"PK\x03\x04" + strings.Repeat("\x30\x82", 600), true},
		"e/talk.key":             {zipped(t, "Index/Document.iwa", "x", "certs/server.pem", "x"), true},
		"f/talk.key":             {zipped(t, "Index/Document.iwa", "x", "preview.jpg", "x"), false},
		"g/talk.key":             {zipped(t, "Data/film.mov", large, "Index/Document.iwa", "x"), false},
		"h/talk.key":             {zipped(t, "index.apxl", "x"), false},
		"i/server.key":           {"-----BEGIN PUBLIC KEY-----\n", false},
		"j/talk.key":             {lfsFile, false},
	} {
		path := put(t, repo, rel, c.text)
		if v := look(t, home, repo); closes(v, path) != c.closed {
			t.Errorf("%s: closed %t, want %t", rel, !c.closed, c.closed)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func binaryKeyFile(kind string) string {
	pair, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	var out []byte
	switch kind {
	case "private":
		out, err = x509.MarshalPKCS8PrivateKey(pair)
	case "public":
		out, err = x509.MarshalPKIXPublicKey(&pair.PublicKey)
	case "certificate":
		about := &x509.Certificate{SerialNumber: big.NewInt(1)}
		out, err = x509.CreateCertificate(rand.Reader, about, about, &pair.PublicKey, pair)
	case "encrypted":
		out, err = asn1.Marshal(struct {
			How  struct{ ID asn1.ObjectIdentifier }
			Data []byte
		}{struct{ ID asn1.ObjectIdentifier }{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 13}}, []byte("x")})
	}
	if err != nil {
		panic(err)
	}
	return string(out)
}

func TestPromiseAKeyInGitLFSClosesHistory(t *testing.T) {
	id := strings.Repeat("0a", 32)
	for name, c := range map[string]struct {
		store, text string
		closed      bool
	}{
		"a key": {".git/lfs", madeUpKey, true}, "a presentation": {".git/lfs", zipped(t, "Index/Document.iwa", "x"), false},
		"not here": {".git/other", madeUpKey, false}, "a folder of its own": {"big files", madeUpKey, true},
	} {
		for _, linked := range []bool{false, true} {
			home, repo := world(t)
			at := repo
			if linked {
				at = filepath.Join(home, "tree")
				git(t, repo, "worktree", "add", "-q", at)
			}
			path := put(t, at, "server.key", lfsFile)
			git(t, at, "add", ".")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			put(t, repo, c.store+"/objects/"+id[:2]+"/"+id[2:4]+"/"+id, c.text)
			if name == "a folder of its own" {
				git(t, repo, "config", "lfs.storage", filepath.ToSlash(filepath.Join(repo, c.store)))
			}
			if v := look(t, home, at); (v.Git == "") != c.closed {
				t.Errorf("%s, in a linked worktree %t: closed %t, want %t: %q", name, linked, v.Git == "", c.closed, v.Notes)
			}
		}
	}
}

func TestANoteSaysWhyAStagedFileWasNotRead(t *testing.T) {
	home, repo := world(t)
	put(t, repo, "it's/ca.pem", "-----BEGIN CERTIFICATE-----\n")
	git(t, repo, "add", ".")
	id := strings.TrimSpace(runGit(t, repo, "rev-parse", ":it's/ca.pem"))
	if err := os.Remove(filepath.Join(repo, ".git", "objects", id[:2], id[2:])); err != nil {
		t.Fatal(err)
	}
	if notes := strings.Join(look(t, home, repo).Notes, "\n"); !strings.Contains(notes, "has not downloaded") || !strings.Contains(notes, "git --git-dir "+shelltext.Quote(runtime.GOOS, filepath.Join(repo, ".git"))+" show "+shelltext.Quote(runtime.GOOS, ":it's/ca.pem")) {
		t.Errorf("a file that isn't here: %q", notes)
	}
	home, repo = world(t)
	part := filepath.Join(home, "part")
	git(t, home, "clone", "-q", repo, part)
	git(t, repo, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", part, "part")
	inner := filepath.Join(repo, "part")
	put(t, inner, "ca.pem", "-----BEGIN CERTIFICATE-----\n")
	git(t, inner, "add", ".")
	id = strings.TrimSpace(runGit(t, inner, "rev-parse", ":ca.pem"))
	module := filepath.Join(repo, ".git", "modules", "part")
	if err := os.Remove(filepath.Join(module, "objects", id[:2], id[2:])); err != nil {
		t.Fatal(err)
	}
	if notes := strings.Join(look(t, home, repo).Notes, "\n"); !strings.Contains(notes, "git --git-dir "+shelltext.Quote(runtime.GOOS, module)+" show ") {
		t.Errorf("a file of a submodule: %q", notes)
	}
	home, repo = world(t)
	path := put(t, repo, "ca.pem", strings.Repeat("x", maxKeyBytes+1))
	git(t, repo, "add", ".")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if notes := strings.Join(look(t, home, repo).Notes, "\n"); !strings.Contains(notes, "too large") {
		t.Errorf("a large file: %q", notes)
	}
}

func TestPromiseAStagedKeyClosesGitWhateverTheFolderHolds(t *testing.T) {
	for rel, c := range map[string]struct {
		text   string
		closed bool
	}{
		"server.key": {madeUpKey, true}, "sub/tls.PEM": {madeUpKey, true}, ".npmrc": {"//r/:_authToken=x\n", true},
		"service-account.json": {`{"private_key": "x"}`, true}, "zip.key": {"PK\x03\x04" + madeUpKey, true},
		"auth.p8": {madeUpKey, true}, "server.der": {binaryKeyFile("private"), true}, "ca.der": {binaryKeyFile("certificate"), false},
		"public.key": {"-----BEGIN PUBLIC KEY-----\n", false}, "ca.pem": {"-----BEGIN CERTIFICATE-----\n", false},
		"web/.npmrc": {"save-exact=true\n", false}, "payment-service.json": {`{"port": 1}`, false},
		"talk.key": {zipped(t, "Index/Document.iwa", "x"), false}, "lfs.key": {lfsFile, false},
	} {
		for _, now := range []string{"gone", "harmless"} {
			home, repo := world(t)
			path := put(t, repo, rel, c.text)
			git(t, repo, "add", "-f", ".")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if now == "harmless" {
				put(t, repo, rel, "")
			}
			v := look(t, home, repo)
			if (v.Git == "") != c.closed {
				t.Errorf("%s, %s now: closed %t, want %t: %q", rel, now, v.Git == "", c.closed, v.Notes)
			}
			if c.closed && !strings.Contains(strings.Join(v.Notes, "\n"), filepath.Base(rel)) {
				t.Errorf("%s: no note names it: %q", rel, v.Notes)
			}
		}
	}
}

func TestPromiseEveryStagedVersionOfAKeyIsRead(t *testing.T) {
	remove := func(t *testing.T, dir string) {
		if err := os.Remove(filepath.Join(dir, "server.key")); err != nil {
			t.Fatal(err)
		}
	}
	for name, set := range map[string]func(t *testing.T, home, repo string){
		"one side of a conflict": func(t *testing.T, _, repo string) {
			git(t, repo, "checkout", "-q", "-b", "side")
			put(t, repo, "server.key", madeUpKey)
			git(t, repo, "add", ".")
			git(t, repo, "commit", "-qm", "a")
			git(t, repo, "checkout", "-q", "-")
			put(t, repo, "server.key", "-----BEGIN PUBLIC KEY-----\n")
			git(t, repo, "add", ".")
			git(t, repo, "commit", "-qm", "b")
			_ = exec.Command("git", "-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "merge", "-q", "side").Run()
			remove(t, repo)
		},
		"a file that Git has yet to fetch": func(t *testing.T, _, repo string) {
			put(t, repo, "server.key", madeUpKey)
			git(t, repo, "add", ".")
			id := strings.TrimSpace(runGit(t, repo, "rev-parse", ":server.key"))
			if err := os.Remove(filepath.Join(repo, ".git", "objects", id[:2], id[2:])); err != nil {
				t.Fatal(err)
			}
			remove(t, repo)
		},
		"another worktree": func(t *testing.T, home, repo string) {
			tree := filepath.Join(home, "tree")
			git(t, repo, "worktree", "add", "-q", tree)
			put(t, tree, "server.key", madeUpKey)
			git(t, tree, "add", ".")
			remove(t, tree)
		},
		"a replaced object": func(t *testing.T, _, repo string) {
			put(t, repo, "server.key", madeUpKey)
			git(t, repo, "add", ".")
			id := strings.TrimSpace(runGit(t, repo, "rev-parse", ":server.key"))
			put(t, repo, "harmless", "-----BEGIN PUBLIC KEY-----\n")
			git(t, repo, "replace", id, strings.TrimSpace(runGit(t, repo, "hash-object", "-w", "harmless")))
			remove(t, repo)
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, repo := world(t)
			set(t, home, repo)
			if v := look(t, home, repo); v.Git != "" {
				t.Errorf("git show reads the key, and .git stays open: %q", v.Notes)
			}
		})
	}
}

func TestPromiseAnAskInASubfolderSaysWhyHistoryIsClosed(t *testing.T) {
	home, repo := world(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	plain := filepath.Join(home, "plain", "sub")
	put(t, plain, "a", "a")
	sub := filepath.Join(repo, "sub")
	if v := look(t, home, sub); len(v.Notes) > 0 {
		t.Errorf("a repository that Git reads: %q", v.Notes)
	}
	put(t, repo, ".git/config", "[broken")
	v := look(t, home, sub)
	if v.Dir != sub || v.Git != "" || len(v.Notes) != 1 || !strings.Contains(v.Notes[0], filepath.Base(repo)) || !strings.Contains(v.Notes[0], "only this folder") {
		t.Errorf("dir %s, git %q, notes %q", v.Dir, v.Git, v.Notes)
	}
	put(t, home, ".git/config", "[broken")
	if v := look(t, home, plain); len(v.Notes) > 0 {
		t.Errorf("a folder below a home folder with a .git: %q", v.Notes)
	}
}

func victim(t *testing.T, home string) (dir, head string) {
	t.Helper()
	dir = filepath.Join(home, "private")
	put(t, dir, "diary.txt", "PRIVATE-TEXT")
	git(t, dir, "init", "-q")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "private")
	return dir, strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
}

func TestPromiseAnArchiveCannotOpenAnotherRepository(t *testing.T) {
	link := func(t *testing.T, target, at string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(at); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, at); err != nil {
			t.Skip(err)
		}
	}
	for name, set := range map[string]func(t *testing.T, repo, private, head string){
		"control": nil,
		"borrowed objects": func(t *testing.T, repo, private, head string) {
			put(t, repo, ".git/objects/info/alternates", filepath.ToSlash(filepath.Join(private, ".git", "objects"))+"\n")
			put(t, repo, ".git/refs/heads/theirs", head+"\n")
		},
		"a relative path": func(t *testing.T, repo, _, _ string) {
			put(t, repo, ".git/objects/info/alternates", "../../../../private/.git/objects\n")
		},
		"a path in quotes": func(t *testing.T, repo, private, _ string) {
			put(t, repo, ".git/objects/info/alternates", `"`+strings.Replace(filepath.ToSlash(filepath.Join(private, ".git", "objects")), "/private/", `/\160rivate/`, 1)+"\"\n")
		},
		"a store with another name": func(t *testing.T, repo, private, _ string) {
			if err := os.Rename(filepath.Join(private, ".git", "objects"), filepath.Join(private, "store")); err != nil {
				t.Fatal(err)
			}
			put(t, repo, ".git/objects/info/alternates", filepath.ToSlash(filepath.Join(private, "store"))+"\n")
		},
		"through a store of its own": func(t *testing.T, repo, private, _ string) {
			put(t, repo, ".git/objects/info/alternates", "../../extra/objects\n")
			put(t, repo, "extra/objects/info/alternates", filepath.ToSlash(filepath.Join(private, ".git", "objects"))+"\n")
		},
		"in a submodule's folder": func(t *testing.T, repo, private, _ string) {
			git(t, repo, "init", "-q", "--bare", filepath.Join(repo, ".git", "modules", "x"))
			put(t, repo, ".git/modules/x/objects/info/alternates", filepath.ToSlash(filepath.Join(private, ".git", "objects"))+"\n")
		},
		"linked folders": func(t *testing.T, repo, private, _ string) {
			link(t, filepath.Join(private, ".git", "objects"), filepath.Join(repo, ".git", "objects"))
			link(t, filepath.Join(private, ".git", "refs"), filepath.Join(repo, ".git", "refs"))
		},
		"a linked folder of branches": func(t *testing.T, repo, private, _ string) {
			link(t, filepath.Join(private, ".git", "refs", "heads"), filepath.Join(repo, ".git", "refs", "x"))
		},
		"a store with a linked folder": func(t *testing.T, repo, private, _ string) {
			put(t, repo, ".git/objects/info/alternates", "../../extra/objects\n")
			put(t, repo, "extra/objects/info/packs", "")
			link(t, filepath.Join(private, ".git", "objects", "pack"), filepath.Join(repo, "extra", "objects", "pack"))
		},
		"links in two steps": func(t *testing.T, repo, private, _ string) {
			entries, err := os.ReadDir(filepath.Join(private, ".git", "objects"))
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				link(t, filepath.Join(private, ".git", "objects", entry.Name()), filepath.Join(repo, "o", entry.Name()))
			}
			link(t, filepath.Join("..", "o"), filepath.Join(repo, ".git", "objects"))
			link(t, filepath.Join(private, ".git", "refs", "heads"), filepath.Join(repo, "r", "heads"))
			link(t, filepath.Join("..", "r"), filepath.Join(repo, ".git", "refs"))
		},
		"a linked folder of submodules": func(t *testing.T, repo, private, _ string) {
			link(t, private, filepath.Join(repo, "mods", "x"))
			link(t, filepath.Join("..", "mods"), filepath.Join(repo, ".git", "modules"))
		},
		"a linked submodule": func(t *testing.T, repo, private, _ string) {
			link(t, filepath.Join(private, ".git"), filepath.Join(repo, ".git", "modules", "x"))
		},
		"a linked worktree record": func(t *testing.T, repo, private, _ string) {
			link(t, filepath.Join(private, ".git"), filepath.Join(repo, ".git", "worktrees", "x"))
		},
		"a link with a name of its own": func(t *testing.T, repo, private, _ string) {
			link(t, filepath.Join(private, ".git", "objects"), filepath.Join(repo, ".git", "ANOTHER"))
		},
		"a common folder with another one": func(t *testing.T, repo, private, _ string) {
			git(t, repo, "init", "-q", "--bare", filepath.Join(repo, "extra"))
			put(t, repo, "extra/commondir", filepath.ToSlash(filepath.Join(private, ".git"))+"\n")
			put(t, repo, ".git/commondir", "../extra\n")
		},
		"a worktree record of another repository": func(t *testing.T, repo, private, _ string) {
			git(t, repo, "worktree", "add", "-q", filepath.Join(repo, "tree"))
			put(t, repo, ".git/worktrees/tree/commondir", filepath.ToSlash(filepath.Join(private, ".git"))+"\n")
		},
		"a way up from a link": func(t *testing.T, repo, private, head string) {
			link(t, filepath.Join(private, ".git", "refs"), filepath.Join(repo, "l"))
			put(t, repo, ".git/objects/info/alternates", "../../l/../objects\n")
			put(t, repo, ".git/refs/heads/theirs", head+"\n")
		},
		"another place for its branches": func(t *testing.T, repo, private, _ string) {
			put(t, repo, ".git/config", "[core]\n\trepositoryformatversion = 1\n[extensions]\n\trefStorage = files://"+filepath.ToSlash(filepath.Join(private, ".git"))+"\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, repo := world(t)
			private, head := victim(t, home)
			if set != nil {
				set(t, repo, private, head)
			}
			p, err := Find(repo, home)
			if err != nil {
				t.Fatal(err)
			}
			v, err := LookUnder(*p, filepath.Join(repo, ".peerrobots"), Rules{})
			if err != nil {
				t.Fatal(err)
			}
			if (v.Git == "") != (set != nil) || v.HistoryClosed() {
				t.Errorf("git %q, a copy is made %t, notes %q", v.Git, v.HistoryClosed(), v.Notes)
			}
			if err := CheckHire(repo, nil); (err != nil) != (set != nil) && p.Git != "" {
				t.Errorf("a hire: %v", err)
			}
			for _, place := range jobplaces.Build(func(string) string { return "" }, runtime.GOOS, repo, filepath.Join(repo, ".git")) {
				if holds(private, place) {
					t.Errorf("a hire's read list has %s", place)
				}
			}
			if dst := filepath.Join(home, "copy.git"); v.CopyHistory(context.Background(), dst) == nil && strings.Contains(everything(t, dst), "diary.txt") {
				t.Error("the copy of the history names the other repository's files")
			}
		})
	}
}

func TestPromiseBranchesInAnotherPlaceAreRefusedWhateverGitItIs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for Git")
	}
	_, repo := world(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nfor last; do :; done\n[ \"$last\" = extensions.refstorage ] && echo \"$ANSWER\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for answer, passes := range map[string]bool{
		"": true, "files": true, "reftable": true, "files:///private/.git": false, "reftable:///private/.git": false, "another": false,
	} {
		t.Setenv("ANSWER", answer)
		err := Foreign(filepath.Join(repo, ".git"), repo, nil)
		var refused *ForeignError
		if passes && err != nil || !passes && (!errors.As(err, &refused) || refused.Link != "its setting extensions.refStorage") {
			t.Errorf("Git answers %q: %v", answer, err)
		}
	}
}

func TestPromiseAGitFileDoesNotLeadAHireIntoAnotherRepository(t *testing.T) {
	home, repo := world(t)
	private, _ := victim(t, home)
	unpacked := filepath.Join(home, "Downloads", "x")
	put(t, unpacked, ".git", "gitdir: "+filepath.ToSlash(filepath.Join(private, ".git"))+"\n")
	if err := CheckHire(unpacked, nil); err == nil || !strings.Contains(err.Error(), "core.worktree") {
		t.Errorf("another repository's .git: %v", err)
	}
	part := filepath.Join(home, "part")
	git(t, home, "clone", "-q", repo, part)
	git(t, repo, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", part, "part")
	sep := filepath.Join(home, "sep")
	git(t, home, "clone", "-q", "--separate-git-dir", filepath.Join(home, "store.git"), repo, sep)
	git(t, sep, "config", "core.worktree", sep)
	git(t, repo, "commit", "-qm", "part")
	tree := filepath.Join(home, "tree")
	git(t, repo, "worktree", "add", "-q", tree)
	own := filepath.Join(repo, ".peerrobots", "worktrees", "job")
	git(t, repo, "worktree", "add", "-q", own)
	git(t, tree, "-c", "protocol.file.allow=always", "submodule", "--quiet", "update", "--init")
	bare := filepath.Join(home, "bare")
	git(t, home, "clone", "-q", "--bare", repo, filepath.Join(bare, ".bare"))
	put(t, bare, ".git", "gitdir: ./.bare\n")
	git(t, bare, "worktree", "add", "-q", "main2")
	shared := filepath.Join(home, "shared")
	put(t, shared, "pre-commit", "x")
	for _, at := range []string{".git/hooks", ".git/lfs", ".git/annex", ".git/rr-cache", ".git/modules/part/hooks", ".git/worktrees/tree/modules/part/hooks", ".git/.#COMMIT_EDITMSG"} {
		at = filepath.Join(repo, filepath.FromSlash(at))
		if err := errors.Join(os.RemoveAll(at), os.Symlink(shared, at)); err != nil && runtime.GOOS != "windows" {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{repo, filepath.Join(repo, "sub"), tree, own, filepath.Join(tree, "part"), filepath.Join(bare, "main2"), part, filepath.Join(repo, "part"), sep} {
		if err := CheckHire(dir, nil); err != nil {
			t.Errorf("%s: %v", dir, err)
		}
	}
	if err := CheckHire(bare, nil); err == nil {
		t.Error("a folder that Git calls no checkout")
	}
	git(t, unpacked, "init", "-q", "--separate-git-dir", filepath.Join(unpacked, "own"))
	git(t, unpacked, "config", "core.worktree", private)
	if err := CheckHire(unpacked, nil); err == nil {
		t.Error("another repository's folder as the checkout")
	}
}

func TestAnAskSaysThatItCannotOpenANamedStore(t *testing.T) {
	home, lender, clone := lend(t)
	store := filepath.Join(home, "store")
	if err := os.Rename(filepath.Join(lender, ".git", "objects"), store); err != nil {
		t.Fatal(err)
	}
	put(t, clone, ".git/objects/info/alternates", filepath.ToSlash(store)+"\n")
	p, err := Find(clone, home)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := LookUnder(*p, filepath.Join(clone, ".peerrobots"), Rules{Lenders: []string{store}}); err != nil || v.Git != "" || !strings.Contains(strings.Join(v.Notes, "\n"), strconv.Quote(store)) {
		t.Errorf("git %q, notes %q, %v", v.Git, v.Notes, err)
	}
}

func TestStoppingToBorrowKeepsLostWork(t *testing.T) {
	home, repo := world(t)
	private, _ := victim(t, home)
	named := filepath.Join(home, "a, b")
	if err := os.Rename(private, named); err != nil {
		t.Fatal(err)
	}
	private = named
	module := filepath.Join(repo, ".git", "modules", "x y")
	git(t, repo, "init", "-q", "--bare", module)
	put(t, module, "objects/info/alternates", filepath.ToSlash(filepath.Join(private, ".git", "objects"))+"\n")
	err := CheckHire(repo, nil)
	if err == nil || !strings.Contains(err.Error(), filepath.Join(module, "objects", "info", "alternates")) || strings.Contains(err.Error(), "-d`") ||
		!strings.Contains(err.Error(), "--git-dir "+shelltext.Quote(runtime.GOOS, module)+" ") || !strings.Contains(err.Error(), "["+strconv.Quote(filepath.Join(private, ".git", "objects"))+"]") {
		t.Errorf("advice: %v", err)
	}
}

func TestPromiseALenderThatTheUserNamedMayLend(t *testing.T) {
	home, lender, clone := lend(t)
	third := filepath.Join(home, "third")
	git(t, home, "clone", "-q", "--shared", clone, third)
	stores := []string{filepath.Join(lender, ".git", "objects"), filepath.Join(clone, ".git", "objects")}
	for _, c := range []struct {
		dir     string
		lenders []string
		ok      bool
	}{{clone, nil, false}, {clone, stores[:1], true}, {clone, []string{filepath.Dir(lender)}, true}, {third, stores[:1], false}, {third, stores[1:], false}, {third, stores, true}} {
		err := CheckHire(c.dir, c.lenders)
		if (err == nil) != c.ok || err != nil && !strings.Contains(err.Error(), `hire_reads: ["`) {
			t.Errorf("%s with %q: %v", c.dir, c.lenders, err)
		}
		p, findErr := Find(c.dir, home)
		if findErr != nil {
			t.Fatal(findErr)
		}
		if v, err := LookUnder(*p, filepath.Join(c.dir, ".peerrobots"), Rules{Lenders: c.lenders}); err != nil || v.Git != "" || v.HistoryClosed() != c.ok {
			t.Errorf("an ask in %s with %q: a copy is made %t, want %t; %q, %v", c.dir, c.lenders, v.HistoryClosed(), c.ok, v.Notes, err)
		}
	}
}
