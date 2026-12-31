package stateroot

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type LinkedError struct{ Path, Fix string }

func (e *LinkedError) Error() string {
	return fmt.Sprintf("peer doesn't write its records through a link, and %s is one. Remove it%s", e.Path, e.Fix)
}

func RefuseLinks(path string) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	folder := filepath.Dir(path)
	if !isLinkOrJunction(path) && !isLinkOrJunction(folder) && !isLinkOrJunction(filepath.Dir(folder)) {
		return nil
	}
	root, err := filepath.Abs(Resolve())
	if err != nil || !withinStateRoot(root, path) {
		return err
	}
	return refuseLinks(root, path)
}

func refuseLinks(root, path string) error {
	if filepath.Base(root) == ".peerrobots" && !Chosen(os.Getenv) && isLinkOrJunction(root) {
		return &LinkedError{Path: root, Fix: ", or set PEERROBOTS_DIR to the folder you want"}
	}
	rel, err := stateRootRel(root, path)
	if err != nil || rel == "." {
		return err
	}
	at := root
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		if at = filepath.Join(at, name); isLinkOrJunction(at) {
			return &LinkedError{Path: at, Fix: ", and move what it leads to back here"}
		}
	}
	return nil
}

func isLinkOrJunction(path string) bool {
	_, err := os.Readlink(path)
	return err == nil
}
