// Package modellist keeps each agent's own list of models for a day, so that peer can choose a model without a fixed name.
package modellist

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
)

const (
	keepFor   = 24 * time.Hour
	fetchWait = 15 * time.Second
	retryWait = 10 * time.Minute
)

// Source is one agent's list for one sign-in.
type Source struct {
	// Dir is where the list is saved. An empty Dir saves nothing.
	Dir string
	// Agent and Account tell saved lists apart. Program is the file that is asked.
	Agent, Account, Program string
	// Fetch asks the agent. Current is false for a list that came with the program, which can still name retired models. A list it can't read is an error.
	Fetch func(context.Context) (text string, current bool, err error)
}

type saved struct {
	Program string    `json:"program"`
	Asked   time.Time `json:"asked"`
	Listed  time.Time `json:"listed"`
	Text    string    `json:"text"`
	Refused []string  `json:"refused,omitempty"`
}

func (s Source) file() string {
	sum := sha256.Sum256([]byte(s.Account))
	return filepath.Join(s.Dir, fmt.Sprintf("models-%s-%x.json", s.Agent, sum[:6]))
}

func (s Source) program() string {
	info, err := os.Stat(s.Program)
	if err != nil {
		return s.Program
	}
	return fmt.Sprintf("%s %d %d", s.Program, info.Size(), info.ModTime().UnixNano())
}

func (s Source) load() (saved, bool) {
	var l saved
	if s.Dir == "" {
		return l, false
	}
	raw, err := fsutil.ReadFile(s.file())
	if err != nil || json.Unmarshal(raw, &l) != nil || l.Program != s.program() {
		return saved{}, false
	}
	return l, true
}

func (s Source) save(l saved) {
	if s.Dir == "" || os.MkdirAll(s.Dir, 0o700) != nil {
		return
	}
	if raw, err := json.Marshal(l); err == nil {
		_ = fsutil.WriteFile(s.file(), raw, 0o600)
	}
}

func fresh(at time.Time, limit time.Duration) bool {
	age := time.Since(at)
	return age >= 0 && age < limit
}

// Text is the agent's list, asked for once a day. When the agent has no current list, it is the last current one this same program gave, else the one that came with the program, else nothing.
func (s Source) Text(ctx context.Context) string {
	l, ok := s.load()
	if ok && (fresh(l.Listed, keepFor) || fresh(l.Asked, retryWait)) {
		return l.Text
	}
	return s.ask(ctx, l)
}

// Again asks the agent now, unless it was asked in the last few minutes.
func (s Source) Again(ctx context.Context) string {
	l, ok := s.load()
	if ok && fresh(l.Asked, retryWait) {
		return l.Text
	}
	return s.ask(ctx, l)
}

func (s Source) ask(ctx context.Context, l saved) string {
	ctx, cancel := context.WithTimeout(ctx, fetchWait)
	defer cancel()
	text, current, err := s.Fetch(ctx)
	l.Program, l.Asked = s.program(), time.Now()
	if err == nil && (current || l.Listed.IsZero()) {
		l.Text = text
	}
	if err == nil && current {
		l.Listed = l.Asked
	}
	s.save(l)
	return l.Text
}

// Refuse makes peer pass over a model that this program can't run safely.
func (s Source) Refuse(model string) {
	l, ok := s.load()
	if ok && !slices.Contains(l.Refused, model) {
		l.Refused = append(l.Refused, model)
		s.save(l)
	}
}

// Refused are the models that Refuse named for this program.
func (s Source) Refused() []string {
	l, _ := s.load()
	return l.Refused
}

var version = regexp.MustCompile(`\d+(\.\d+)*`)

// Newest is the model with the highest version among those that pattern matches as a whole. A name without a version is newer than any version, because vendors drop it when they stop numbering.
func Newest(models []string, pattern *regexp.Regexp) string {
	best := ""
	for _, m := range models {
		if pattern.FindString(m) != m || m == "" {
			continue
		}
		if best == "" || CompareVersions(version.FindString(m), version.FindString(best)) > 0 {
			best = m
		}
	}
	return best
}

// CompareVersions orders two dotted versions. An empty one is the newest.
func CompareVersions(a, b string) int {
	switch {
	case a == b:
		return 0
	case a == "":
		return 1
	case b == "":
		return -1
	}
	number := func(s string) (parts []int) {
		for part := range strings.SplitSeq(s, ".") {
			n, _ := strconv.Atoi(part)
			parts = append(parts, n)
		}
		return parts
	}
	return slices.Compare(number(a), number(b))
}
