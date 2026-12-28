// Package docmatrix reads the per-seat fence table in
// docs/windows/support.md, so each driver's tests can check the published
// table against what that driver's ceiling reports on windows. It is used
// only from tests.
package docmatrix

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Slats is the column order of the table.
var Slats = []string{"fs", "net", "services", "ledger", "secrets"}

// WindowsRow returns the enforcement word per slat for seat, as written in
// the "The fence on native Windows" table. Bold markers are stripped.
func WindowsRow(seat string) (map[string]string, error) {
	root, err := moduleRoot()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(root, "docs", "windows", "support.md")
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	inTable := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "## ") {
			inTable = line == "## The fence on native Windows"
			continue
		}
		if !inTable || !strings.HasPrefix(line, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(strings.ReplaceAll(cells[i], "*", ""))
		}
		if len(cells) != 1+len(Slats) || !strings.HasPrefix(cells[0], seat) {
			continue
		}
		row := make(map[string]string, len(Slats))
		for i, slat := range Slats {
			row[slat] = cells[i+1]
			if row[slat] == "not enforced" {
				row[slat] = "honor"
			}
		}
		return row, nil
	}
	return nil, fmt.Errorf("docmatrix: no %q row in the windows fence table of %s", seat, path)
}

func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("docmatrix: no go.mod above the working directory")
		}
		dir = parent
	}
}
