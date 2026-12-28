//go:build failpoint

package failpoint

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

var occurrenceCounter struct {
	sync.Mutex
	bySpec map[string]int
}

func Hit(name string) {
	spec := os.Getenv("PEER_FAILPOINT")
	if spec == "" {
		return
	}
	selector, action, hasAction := strings.Cut(spec, ":")
	want, occurrence, err := parseSelector(selector)
	if err != nil {
		panic(fmt.Sprintf("peer failpoint: invalid selector %q: %v", selector, err))
	}
	if want != name {
		return
	}
	occurrenceCounter.Lock()
	if occurrenceCounter.bySpec == nil {
		occurrenceCounter.bySpec = make(map[string]int)
	}
	occurrenceCounter.bySpec[spec]++
	hit := occurrenceCounter.bySpec[spec] == occurrence
	occurrenceCounter.Unlock()
	if !hit {
		return
	}
	if !hasAction || action == "" || action == "panic" {
		panic("peer failpoint: " + name)
	}
	switch {
	case action == "exit":
		os.Exit(137)
	case strings.HasPrefix(action, "sleep:"):
		ms, err := strconv.Atoi(strings.TrimPrefix(action, "sleep:"))
		if err != nil || ms < 0 {
			panic(fmt.Sprintf("peer failpoint %s: invalid sleep action %q", name, action))
		}
		time.Sleep(time.Duration(ms) * time.Millisecond)
	default:
		panic(fmt.Sprintf("peer failpoint %s: unknown action %q", name, action))
	}
}

func parseSelector(selector string) (string, int, error) {
	name, rawOccurrence, selected := strings.Cut(selector, "@")
	if name == "" {
		return "", 0, fmt.Errorf("empty name")
	}
	if !selected {
		return name, 1, nil
	}
	if rawOccurrence == "" || strings.Contains(rawOccurrence, "@") {
		return "", 0, fmt.Errorf("occurrence must be a positive integer")
	}
	occurrence, err := strconv.Atoi(rawOccurrence)
	if err != nil || occurrence < 1 {
		return "", 0, fmt.Errorf("occurrence must be a positive integer")
	}
	return name, occurrence, nil
}
