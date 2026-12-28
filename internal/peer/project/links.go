package project

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

type linkedFile struct {
	path  string
	id    seatfile.FileID
	links uint64
}

const otherAppsData = "/Library/Containers/"

var identify = seatfile.Identify

var errTooMany = errors.New("it holds too many files to look through")

func files(root string, left *int, each func(string)) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if *left--; *left < 0 {
			return errTooMany
		}
		if d.Type().IsRegular() {
			each(path)
		}
		return nil
	})
}

func otherNames(p Place, found findings, hide, credentials []string) ([]string, error) {
	left := maxEntries
	seen, hidden, wanted := map[seatfile.FileID]uint64{}, map[seatfile.FileID]bool{}, map[seatfile.FileID]uint64{}
	for _, f := range found.linked {
		seen[f.id]++
	}
	counted := map[string]bool{}
	mark := func(path string) {
		id, links, err := identify(path)
		if err != nil || links < 2 || counted[path] {
			return
		}
		counted[path], hidden[id] = true, true
		seen[id]++
		wanted[id] = links
	}
	for _, path := range hide {
		if err := files(path, &left, mark); err != nil {
			return nil, err
		}
	}
	if slices.ContainsFunc(found.linked, func(f linkedFile) bool { return !hidden[f.id] && seen[f.id] < f.links }) {
		for _, path := range credentials {
			if strings.Contains(path, otherAppsData) {
				continue
			}
			if err := files(path, &left, mark); err != nil {
				return nil, err
			}
		}
	}
	var out []string
	for _, f := range found.linked {
		if hidden[f.id] {
			out = append(out, f.path)
		}
	}
	for id, links := range wanted {
		if seen[id] >= links {
			delete(wanted, id)
		}
	}
	if len(wanted) == 0 {
		return out, nil
	}
	for _, path := range append(slices.Clone(found.packages), p.Git) {
		if path == "" {
			continue
		}
		err := files(path, &left, func(path string) {
			if id, _, err := identify(path); err == nil && wanted[id] != 0 && !slices.Contains(hide, path) {
				out = append(out, path)
			}
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
