package project

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/asn1"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

const (
	maxKeynoteEntries = 100_000
	maxStagedKeynote  = 256 << 20
)

var lfsText = regexp.MustCompile(`^version https://git-lfs\.github\.com/spec/v1\n(ext-\d-[a-z0-9.-]{1,32} sha256:[0-9a-f]{64}\n)*oid sha256:([0-9a-f]{64})\nsize \d{1,19}\n?$`)

var keynoteParts = []string{"Index/Document.iwa", "Index.zip", "index.apxl", "index.apxl.gz"}

func keynote(name string, file io.ReaderAt, size int64) bool {
	if !strings.EqualFold(filepath.Ext(name), ".key") {
		return false
	}
	var start [4]byte
	if n, _ := file.ReadAt(start[:], 0); n < len(start) || string(start[:]) != "PK\x03\x04" {
		return false
	}
	archive, err := zip.NewReader(file, size)
	if err != nil || len(archive.File) > maxKeynoteEntries {
		return false
	}
	return slices.ContainsFunc(archive.File, func(f *zip.File) bool { return slices.Contains(keynoteParts, f.Name) }) &&
		!slices.ContainsFunc(archive.File, func(f *zip.File) bool { return secretName(path.Base(f.Name)) || maybeSecret(path.Base(f.Name)) })
}

func lfsPointer(text []byte) bool {
	return len(text) < 1024 && lfsText.Match(text)
}

func secretContent(name string, file io.ReaderAt, size int64) bool {
	if size == 0 {
		return false
	}
	text, err := io.ReadAll(io.NewSectionReader(file, 0, min(size, maxKeyBytes)))
	if err != nil {
		return true
	}
	if keynote(name, file, size) {
		return bytes.Contains(bytes.ReplaceAll(text, []byte{0}, nil), []byte("PRIVATE KEY"))
	}
	if lfsPointer(text) {
		return secretText.Match(text)
	}
	return size > maxKeyBytes || secretIn(name, text) || hasEnding(strings.ToLower(name), keyFiles) && binaryKey(text)
}

func binaryKey(text []byte) bool {
	var all, first, second asn1.RawValue
	if _, err := asn1.Unmarshal(text, &all); err != nil || all.Tag != asn1.TagSequence {
		return false
	}
	rest, err := asn1.Unmarshal(all.Bytes, &first)
	if err != nil {
		return false
	}
	_, err = asn1.Unmarshal(rest, &second)
	return err == nil && (first.Tag == asn1.TagInteger && len(first.Bytes) == 1 || second.Tag == asn1.TagOctetString)
}

func holdsSecret(path string) bool { return holdsSecretAs(path, path) }

func holdsSecretAs(name, path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	return secretContent(name, f, info.Size())
}

type stagedFile struct{ id, name string }

func secretBlob(ctx context.Context, git string, files []stagedFile) (why string, err error) {
	if len(files) == 0 {
		return "", nil
	}
	var ids strings.Builder
	for _, f := range files {
		ids.WriteString(f.id + "\n")
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	cmd := gitAt(ctx, git, "--no-replace-objects", "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(ids.String())
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	defer func() { stop(); _ = cmd.Wait() }()
	from := bufio.NewReaderSize(out, 1<<16)
	for _, f := range files {
		head, err := from.ReadString('\n')
		if err != nil {
			return "", fmt.Errorf("read %s: %w", f.name, err)
		}
		if strings.HasSuffix(head, " missing\n") {
			return fmt.Sprintf("Git has not downloaded %q, so peer can't check it for a key. To download it, run `git --git-dir %s show %s`", f.name, shelltext.Quote(runtime.GOOS, git), shelltext.Quote(runtime.GOOS, ":"+f.name)), nil
		}
		var id, kind string
		var size int64
		if n, _ := fmt.Sscanf(head, "%s %s %d", &id, &kind, &size); n != 3 || kind != "blob" {
			return "", fmt.Errorf("Git answered %q for %s", strings.TrimSpace(head), f.name)
		}
		most := int64(maxKeyBytes)
		if strings.EqualFold(path.Ext(f.name), ".key") {
			most = maxStagedKeynote
		}
		if size > most {
			return fmt.Sprintf("the staged file %q is too large for peer to check for a key", f.name), nil
		}
		text := make([]byte, size+1)
		if _, err := io.ReadFull(from, text); err != nil {
			return "", fmt.Errorf("read %s: %w", f.name, err)
		}
		text = text[:size]
		if secretContent(f.name, bytes.NewReader(text), size) || lfsPointer(text) && secretInLFS(ctx, git, f.name, text) {
			return fmt.Sprintf("it holds %q, which looks like a credential", f.name), nil
		}
	}
	return "", nil
}

func secretInLFS(ctx context.Context, git, name string, pointer []byte) bool {
	owner := git
	if up := filepath.Dir(git); filepath.Base(up) == "worktrees" {
		owner = filepath.Dir(up)
	}
	stores := []string{filepath.Join(owner, "lfs")}
	out, _ := gitAt(ctx, git, "config", "--type=path", "--get", "lfs.storage").Output()
	if moved := filepath.FromSlash(strings.TrimRight(string(out), "\r\n")); filepath.IsAbs(moved) {
		stores = append(stores, moved)
	} else if moved != "" {
		stores = append(stores, filepath.Join(owner, moved), filepath.Join(git, moved))
	}
	id := string(lfsText.FindSubmatch(pointer)[2])
	return slices.ContainsFunc(stores, func(store string) bool {
		return holdsSecretAs(name, filepath.Join(store, "objects", id[:2], id[2:4], id))
	})
}
