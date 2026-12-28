package worktree

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func becomeJunction(t *testing.T, dir, target string) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	sub, err := windows.UTF16FromString(`\??\` + target)
	if err != nil {
		t.Fatal(err)
	}
	show, err := windows.UTF16FromString(target)
	if err != nil {
		t.Fatal(err)
	}
	var names []byte
	for _, u := range append(append([]uint16{}, sub...), show...) {
		names = binary.LittleEndian.AppendUint16(names, u)
	}
	buf := binary.LittleEndian.AppendUint32(nil, windows.IO_REPARSE_TAG_MOUNT_POINT)
	for _, v := range []int{8 + len(names), 0, 0, 2 * (len(sub) - 1), 2 * len(sub), 2 * (len(show) - 1)} {
		buf = binary.LittleEndian.AppendUint16(buf, uint16(v))
	}
	buf = append(buf, names...)
	var n uint32
	if err := windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &buf[0], uint32(len(buf)), nil, 0, &n, nil); err != nil {
		t.Fatal(err)
	}
}

func junctionLane(t *testing.T) (repo, wt, branch, outside string) {
	t.Helper()
	repo, outside = newTestRepo(t), t.TempDir()
	put(t, filepath.Join(repo, "docs", "a.txt"), "a\n")
	put(t, filepath.Join(repo, ".gitignore"), "node_modules/\n")
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-qm", "test: docs")
	put(t, filepath.Join(outside, "a.txt"), "decoy key\n")
	branch = BranchName("codex", "eng_junction")
	wt, err := Create(context.Background(), repo, filepath.Join(repo, ".peerrobots", "worktrees"), "eng_junction", branch, "")
	if err != nil {
		t.Fatal(err)
	}
	return repo, wt, branch, outside
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func empty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCaptureNeverCommitsWhatAJunctionLeadsTo(t *testing.T) {
	requireCaptureAutoGit(t)
	for where, rel := range map[string]string{"a new folder": "leak", "a deep folder": "x/y/leak", "a tracked folder": "docs", "the worktree itself": "."} {
		t.Run(where, func(t *testing.T) {
			repo, wt, branch, outside := junctionLane(t)
			at := filepath.Join(wt, rel)
			if err := os.MkdirAll(at, 0o700); err != nil {
				t.Fatal(err)
			}
			empty(t, at)
			becomeJunction(t, at, outside)
			_, err := Capture(context.Background(), repo, wt, branch, "", "chore(hire): capture")
			if err == nil || !strings.Contains(err.Error(), at+" is a junction") {
				t.Errorf("capture = %v, want a refusal that names %s", err, at)
			}
			if got, base := gitRun(t, repo, "rev-parse", branch), gitRun(t, repo, "rev-parse", "HEAD"); got != base {
				t.Errorf("a commit was made:\n%s", gitRun(t, repo, "show", branch))
			}
		})
	}
}

func TestCaptureKeepsWorkBesideAnIgnoredJunction(t *testing.T) {
	requireCaptureAutoGit(t)
	repo, wt, branch, outside := junctionLane(t)
	put(t, filepath.Join(wt, "new.txt"), "work\n")
	at := filepath.Join(wt, "node_modules", "pkg")
	if err := os.MkdirAll(at, 0o700); err != nil {
		t.Fatal(err)
	}
	becomeJunction(t, at, outside)
	res, err := Capture(context.Background(), repo, wt, branch, "", "chore(hire): capture")
	if err != nil || res.FilesChanged != 1 {
		t.Fatalf("capture = %+v, %v", res, err)
	}
}

func TestStagedFilesMustStillBeInTheFolder(t *testing.T) {
	repo, wt, _, outside := junctionLane(t)
	ctx, err := pinLane(context.Background(), repo, wt)
	if err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(wt, "leak")
	if err := os.Mkdir(at, 0o700); err != nil {
		t.Fatal(err)
	}
	becomeJunction(t, at, outside)
	if _, err := run(ctx, wt, "git", "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(at); err != nil {
		t.Fatal(err)
	}
	if err := stagedFilesAreHere(ctx, wt); err == nil {
		t.Error("a file staged through a junction that is gone again was accepted")
	}
}

func TestAnArchiveHoldsTheLinkAndNotTheFilesBehindIt(t *testing.T) {
	repo, wt, branch, outside := junctionLane(t)
	at := filepath.Join(wt, "leak")
	if err := os.Mkdir(at, 0o700); err != nil {
		t.Fatal(err)
	}
	becomeJunction(t, at, outside)
	saved, err := DoIn(context.Background(), repo, wt, branch, t.TempDir(), "eng_junction")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(saved.TarPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	links := 0
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeSymlink && strings.HasSuffix(h.Name, "/leak") && h.Linkname == outside {
			links++
		}
		if strings.Contains(h.Name, "leak/") {
			t.Errorf("the archive holds %s", h.Name)
		}
	}
	if links != 1 {
		t.Errorf("the archive holds %d links to %s, want 1", links, outside)
	}
}

func TestRemovingAWorktreeKeepsWhatAJunctionLeadsTo(t *testing.T) {
	for where, rel := range map[string]string{"a new folder": "leak", "an ignored folder": "node_modules/pkg", "a tracked folder": "docs", "the worktree itself": "."} {
		for how, remove := range map[string]func(repo, wt, branch, tars string) error{
			"remove": func(repo, wt, _, _ string) error {
				return Remove(context.Background(), repo, wt, RemoveOptions{Force: true})
			},
			"remove without force": func(repo, wt, _, _ string) error {
				return Remove(context.Background(), repo, wt, RemoveOptions{})
			},
			"destroy": func(repo, wt, branch, tars string) error {
				ctx := context.Background()
				saved, err := DoIn(ctx, repo, wt, branch, tars, "eng_junction")
				if err != nil {
					return err
				}
				return Destroy(ctx, repo, wt, branch, "", DestroyOptions{Archive: saved, Destructive: true, Actor: "test"})
			},
		} {
			t.Run(where+" "+how, func(t *testing.T) {
				repo, wt, branch, outside := junctionLane(t)
				at := filepath.Join(wt, rel)
				if err := os.MkdirAll(at, 0o700); err != nil {
					t.Fatal(err)
				}
				empty(t, at)
				becomeJunction(t, at, outside)
				err := remove(repo, wt, branch, t.TempDir())
				_, left := os.Lstat(wt)
				if refused := rel == "." || rel != "node_modules/pkg" && how == "remove without force"; refused != (err != nil) || refused != (left == nil) {
					t.Errorf("remove = %v; worktree left: %t", err, left == nil)
				}
				if _, err := os.Stat(filepath.Join(outside, "a.txt")); err != nil {
					t.Errorf("the file outside was deleted: %v", err)
				}
			})
		}
	}
}

func TestARefusedRemovalPutsTheLinksBack(t *testing.T) {
	repo, wt, _, outside := junctionLane(t)
	link := filepath.Join(wt, "node_modules", "pkg")
	if err := os.MkdirAll(link, 0o700); err != nil {
		t.Fatal(err)
	}
	becomeJunction(t, link, outside)
	put(t, filepath.Join(wt, "unsaved.txt"), "work\n")
	if err := Remove(context.Background(), repo, wt, RemoveOptions{}); err == nil {
		t.Fatal("Git removed a worktree with unsaved work")
	}
	if got, err := os.ReadFile(filepath.Join(link, "a.txt")); string(got) != "decoy key\n" {
		t.Errorf("the link is gone: %q, %v", got, err)
	}
	beside, err := os.ReadDir(filepath.Dir(wt))
	if err != nil || len(beside) != 1 {
		t.Errorf("left beside the worktree: %v, %v", beside, err)
	}
}

func TestCheckCallerKnowsAFolderByItsWindowsSpellings(t *testing.T) {
	ctx, repo, other, top := context.Background(), gitTestRepo(t), gitTestRepo(t), t.TempDir()
	for where, root := range map[string]string{"inside the repository": ".peerrobots/worktrees", "outside it": filepath.Join(top, "kept folders")} {
		lane, err := Create(ctx, repo, root, "eng_0123456789abcdefghjkmnpqrs", BranchName("codex", strings.Fields(where)[0]), "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		long, err := windows.UTF16PtrFromString(lane)
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]uint16, 1024)
		if n, err := windows.GetShortPathName(long, &buf[0], uint32(len(buf))); err != nil || n == 0 {
			t.Fatal(err)
		}
		short, link := windows.UTF16ToString(buf), filepath.Join(top, strings.Fields(where)[0])
		if strings.EqualFold(short, lane) || !strings.Contains(filepath.Base(short), "~") {
			t.Fatalf("this disk makes no short names, so the test shows nothing: %s", short)
		}
		linkFolder(t, lane, link)
		names := []string{lane, strings.ToUpper(lane), short, link, `\\?\` + lane, filepath.ToSlash(lane)}
		for _, name := range names {
			if err := CheckCaller(ctx, name); err != nil {
				t.Errorf("%s: an untouched folder was refused as %s: %v", where, name, err)
			}
		}
		if err := os.WriteFile(filepath.Join(lane, ".git"), []byte("gitdir: "+filepath.ToSlash(other)+"/.git\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if err := CheckCaller(ctx, name); err == nil {
				t.Errorf("%s: a swapped .git was accepted as %s", where, name)
			}
		}
	}
}
