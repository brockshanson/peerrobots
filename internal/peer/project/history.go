package project

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

const (
	copyWait = time.Minute
	noBlob   = "peer hides this file.\n"
)

var maxHistoryKiB = 2 << 20

// ErrNoHistory means that there is nothing to copy: Git is open to the ask, or it holds no commit.
var ErrNoHistory = errors.New("there is no history to copy")

// HistoryClosed says that peer found Git history of this project and closed it.
func (v View) HistoryClosed() bool { return v.Git == "" && v.Found.Git != "" && !v.foreign }

// CopyHistory writes a new Git folder at dst with every commit of the project,
// but without the contents of any file that ever had a hidden name. In their
// place Git shows a line that says so. Settings, which can hold tokens, stay out.
// On an error nothing is left at dst.
func (v View) CopyHistory(ctx context.Context, dst string) (err error) {
	if !v.HistoryClosed() {
		return ErrNoHistory
	}
	ctx, cancel := context.WithTimeout(ctx, copyWait)
	defer cancel()
	c := historyCopy{ctx: ctx, from: v.Found.Git, to: dst}
	if err := c.checkSize(); err != nil {
		return err
	}
	if err := c.readRefs(v.Found.Dir); err != nil {
		return err
	}
	hides, err := v.hidesInHistory(ctx)
	if err != nil {
		return err
	}
	if err := os.Mkdir(dst, 0o700); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(dst))
		}
	}()
	if err := c.start(); err != nil {
		return err
	}
	if err := c.findHidden(hides); err != nil {
		return err
	}
	if err := c.pack(); err != nil {
		return err
	}
	if err := c.writeRefs(); err != nil {
		return err
	}
	return c.check()
}

type historyCopy struct {
	ctx         context.Context
	from, to    string
	head        string
	tips        []byte
	refs        map[string]string
	hidden      map[string]bool
	empty, note string
}

func (c *historyCopy) git(dir string, args ...string) *exec.Cmd {
	return seatfile.GitAt(c.ctx, dir, append([]string{"--no-replace-objects"}, args...)...)
}

func (c *historyCopy) output(cmd *exec.Cmd, in []byte) (string, error) {
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stderr = bytes.NewReader(in), &stderr
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), c.failed(err, &stderr)
}

func (c *historyCopy) failed(err error, stderr *bytes.Buffer) error {
	switch {
	case err == nil:
		return nil
	case c.ctx.Err() != nil:
		return errors.New("copying it took too long")
	}
	line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
	return fmt.Errorf("copy the Git history: %w: %s", err, line)
}

func (c *historyCopy) checkSize() error {
	out, err := c.output(c.git(c.from, "count-objects", "-v"), nil)
	if err != nil {
		return err
	}
	total := 0
	for _, line := range strings.Split(out, "\n") {
		if name, size, ok := strings.Cut(line, ": "); ok && (name == "size" || name == "size-pack") {
			kib, _ := strconv.Atoi(strings.TrimSpace(size))
			total += kib
		}
	}
	if total > maxHistoryKiB {
		return errors.New("it is too large to copy without its credential files")
	}
	return nil
}

func (c *historyCopy) readRefs(dir string) error {
	c.refs = map[string]string{}
	out, err := c.output(c.git(c.from, "for-each-ref", "--format=%(objectname) %(objecttype) %(refname) %(*objecttype)"), nil)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || strings.HasPrefix(f[2], "refs/replace/") {
			continue
		}
		if f[1] == "commit" || f[1] == "tag" && len(f) == 4 && f[3] == "commit" {
			c.refs[f[2]] = f[0]
		}
	}
	tips := slices.Collect(maps.Values(c.refs))
	if out, err := worktree.CallerGit(c.ctx, dir, "rev-parse", "--verify", "--quiet", "HEAD^{commit}").Output(); err == nil {
		c.head = strings.TrimSpace(string(out))
		tips = append(tips, c.head)
		if out, err := worktree.CallerGit(c.ctx, dir, "symbolic-ref", "--quiet", "HEAD").Output(); err == nil {
			if branch := strings.TrimSpace(string(out)); c.refs[branch] == c.head {
				c.head = "ref: " + branch
			}
		}
	}
	if len(tips) == 0 {
		return ErrNoHistory
	}
	slices.Sort(tips)
	c.tips = []byte(strings.Join(slices.Compact(tips), "\n") + "\n")
	return nil
}

func (c *historyCopy) start() (err error) {
	format, err := c.output(c.git(c.from, "rev-parse", "--show-object-format"), nil)
	if err != nil {
		return err
	}
	init := c.git(c.to, "-c", "init.defaultRefFormat=files", "init", "--quiet", "--bare", "--template=", "--object-format="+format)
	if _, err = c.output(init, nil); err != nil {
		return err
	}
	shallow, err := os.ReadFile(filepath.Join(c.from, "shallow"))
	if err == nil {
		err = os.WriteFile(filepath.Join(c.to, "shallow"), shallow, 0o600)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if c.empty, err = c.output(c.git(c.to, "hash-object", "--stdin"), nil); err != nil {
		return err
	}
	c.note, err = c.output(c.git(c.to, "hash-object", "-w", "--stdin"), []byte(noBlob))
	return err
}

func (c *historyCopy) pipe(first, second *exec.Cmd, in []byte, use func(*bufio.Reader, io.Writer) error) error {
	ctx, stop := context.WithCancel(c.ctx)
	defer stop()
	var firstErr, secondErr bytes.Buffer
	first.Stdin, first.Stderr = bytes.NewReader(in), &firstErr
	out, err := first.StdoutPipe()
	if err != nil {
		return err
	}
	var into io.WriteCloser
	if second != nil {
		second.Stderr = &secondErr
		if into, err = second.StdinPipe(); err != nil {
			return err
		}
		if err := second.Start(); err != nil {
			return err
		}
	}
	if err := first.Start(); err != nil {
		if second != nil {
			_ = second.Process.Kill()
			_ = second.Wait()
		}
		return err
	}
	useErr := use(bufio.NewReaderSize(out, 1<<16), into)
	if useErr != nil {
		_ = first.Process.Kill()
	}
	err = c.failed(first.Wait(), &firstErr)
	if second != nil {
		if useErr != nil || err != nil {
			// Its list is not whole, so it must not finish a pack.
			_ = second.Process.Kill()
		}
		_ = into.Close()
		waitErr := c.failed(second.Wait(), &secondErr)
		if err == nil {
			err = waitErr
		}
	}
	if ctx.Err() == nil && useErr != nil {
		return useErr
	}
	return err
}

// findHidden goes by every name that a file ever had, because the same contents can sit under two.
func (c *historyCopy) findHidden(hides func(string) bool) error {
	commits, err := c.output(c.git(c.from, "rev-list", "--stdin"), c.tips)
	if err != nil {
		return err
	}
	c.hidden = map[string]bool{}
	known := map[string]bool{}
	list := c.git(c.from, "diff-tree", "--stdin", "--no-commit-id", "-r", "-m", "--root", "--raw", "--no-abbrev", "--no-renames", "--ignore-submodules=none", "-z")
	return c.pipe(list, nil, []byte(commits+"\n"), func(out *bufio.Reader, _ io.Writer) error {
		for {
			change, err := out.ReadString(0)
			if err == io.EOF && change == "" {
				return nil
			}
			name, nameErr := out.ReadString(0)
			f := strings.Fields(strings.TrimRight(change, "\x00"))
			if err != nil || nameErr != nil || len(f) != 5 || !strings.HasPrefix(f[0], ":") {
				return errors.New("Git listed the history in a way peer can't read")
			}
			if f[4] == "D" || f[1] == "160000" || f[3] == c.empty {
				continue
			}
			name = strings.TrimSuffix(name, "\x00")
			hide, seen := known[name]
			if !seen {
				hide = hides(name)
				known[name] = hide
			}
			if hide {
				c.hidden[f[3]] = true
			}
		}
	})
}

func (c *historyCopy) pack() error {
	list := c.git(c.from, "rev-list", "--objects", "--stdin")
	pack := c.git(c.from, "pack-objects", "--quiet", "--delta-base-offset", filepath.Join(c.to, "objects", "pack", "pack"))
	return c.pipe(list, pack, c.tips, func(out *bufio.Reader, into io.Writer) error {
		w := bufio.NewWriterSize(into, 1<<16)
		for {
			line, err := out.ReadString('\n')
			if id, _, _ := strings.Cut(strings.TrimRight(line, "\n"), " "); id != "" && !c.hidden[id] {
				if _, err := w.WriteString(line); err != nil {
					return nil
				}
			}
			if err == io.EOF {
				_ = w.Flush()
				return nil
			}
			if err != nil {
				return err
			}
		}
	})
}

func (c *historyCopy) writeRefs() error {
	for id := range c.hidden {
		c.refs["refs/replace/"+id] = c.note
	}
	var packed strings.Builder
	for _, name := range slices.Sorted(maps.Keys(c.refs)) {
		fmt.Fprintf(&packed, "%s %s\n", c.refs[name], name)
	}
	if err := os.WriteFile(filepath.Join(c.to, "packed-refs"), []byte(packed.String()), 0o600); err != nil {
		return err
	}
	if c.head == "" {
		return nil
	}
	return os.WriteFile(filepath.Join(c.to, "HEAD"), []byte(c.head+"\n"), 0o600)
}

func (c *historyCopy) check() error {
	if len(c.hidden) == 0 {
		return nil
	}
	ids := slices.Collect(maps.Keys(c.hidden))
	out, err := c.output(c.git(c.to, "cat-file", "--batch-check"), []byte(strings.Join(ids, "\n")+"\n"))
	if err != nil {
		return err
	}
	if missing := strings.Count(out+"\n", " missing\n"); missing != len(ids) {
		return fmt.Errorf("the copy still holds %d hidden files", len(ids)-missing)
	}
	return nil
}

func (v View) hidesInHistory(ctx context.Context) (func(string) bool, error) {
	dirs, err := checkouts(ctx, v.Found.Git)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(dirs, v.Found.Dir) {
		dirs = append(dirs, v.Found.Dir)
	}
	named := map[string]bool{}
	for _, dir := range dirs {
		for _, file := range v.named {
			if rel, err := filepath.Rel(dir, file); err == nil && rel != "." && filepath.IsLocal(rel) {
				named[strings.ToLower(filepath.ToSlash(rel))] = true
			}
		}
	}
	return func(name string) bool {
		if base := path.Base(name); secretName(base) || maybeSecret(base) {
			return true
		}
		lower := strings.ToLower(name)
		for at := lower; at != "."; at = path.Dir(at) {
			if base := path.Base(at); named[at] || base == ".peerrobots" || at != lower && slices.Contains(secretFolders, base) {
				return true
			}
		}
		return slices.ContainsFunc(dirs, func(dir string) bool {
			_, hidden := v.Patterns.Under(dir, name)
			return hidden
		})
	}, nil
}
