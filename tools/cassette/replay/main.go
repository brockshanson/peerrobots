// Command replay stands in for a vendor seat CLI. Copied or linked as
// `codex`, `claude`, `agy` or `copilot`, it answers from cassettes in the
// `cassettes/` directory beside it, so the real driver argv and spawn
// environment reach a real process and nothing reaches a provider. Cassette
// selection reads the directory, never the environment, because every
// driver scrubs its spawn environment to an allowlist.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type cassette struct {
	Name     string   `json:"-"`
	Argv     []string `json:"argv"`
	Stdout   string   `json:"stdout_file"`
	Stderr   string   `json:"stderr_file"`
	Exit     int      `json:"exit"`
	DelayMS  int      `json:"delay_ms"`
	DrainIn  bool     `json:"drain_stdin"`
	Requires []string `json:"env_required"`
}

type call struct {
	Argv     []string `json:"argv"`
	EnvNames []string `json:"env_names"`
	Cassette string   `json:"cassette,omitempty"`
	Miss     string   `json:"miss,omitempty"`
}

var cassetteDir string

func main() {
	self, err := os.Executable()
	if err != nil {
		fail(98, "replay: %v", err)
	}
	if real, err := filepath.EvalSymlinks(self); err == nil {
		self = real
	}
	dir := filepath.Join(filepath.Dir(self), "cassettes")
	if cassetteDir != "" {
		dir = cassetteDir
	}
	args := os.Args[1:]
	var names []string
	for _, kv := range os.Environ() {
		names = append(names, strings.SplitN(kv, "=", 2)[0])
	}
	sort.Strings(names)
	rec := call{Argv: args, EnvNames: names}
	c, miss := pick(dir, args)
	if c == nil {
		rec.Miss = miss
		logCall(dir, rec)
		fail(97, "replay: no cassette matches argv %q (%s)", args, miss)
	}
	rec.Cassette = c.Name
	logCall(dir, rec)
	if c.DrainIn {
		_, _ = os.Stdin.Read(make([]byte, 1<<20))
	}
	time.Sleep(time.Duration(c.DelayMS) * time.Millisecond)
	copyFile(dir, c.Stderr, os.Stderr)
	copyFile(dir, c.Stdout, os.Stdout)
	os.Exit(c.Exit)
}

func pick(dir string, args []string) (*cassette, string) {
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	sort.Strings(files)
	if len(files) == 0 {
		return nil, "no cassettes in " + dir
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var c cassette
		if json.Unmarshal(raw, &c) != nil {
			fail(98, "replay: bad cassette %s", f)
		}
		c.Name = strings.TrimSuffix(filepath.Base(f), ".json")
		if matches(c.Argv, args) && envOK(c.Requires) {
			return &c, ""
		}
	}
	return nil, fmt.Sprintf("%d cassettes, none matched", len(files))
}

func matches(patterns, args []string) bool {
	for _, p := range patterns {
		found := false
		for _, a := range args {
			if re, ok := strings.CutPrefix(p, "re:"); ok {
				found = regexp.MustCompile(re).MatchString(a)
			} else {
				found = a == p
			}
			if found {
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func envOK(required []string) bool {
	for _, k := range required {
		if _, ok := os.LookupEnv(k); !ok {
			return false
		}
	}
	return true
}

func copyFile(dir, name string, w *os.File) {
	if name == "" {
		return
	}
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		fail(98, "replay: %v", err)
	}
	_, _ = w.Write(b)
}

func logCall(dir string, c call) {
	f, err := os.OpenFile(filepath.Join(dir, "calls.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(c)
	_, _ = f.Write(append(b, '\n'))
}

func fail(code int, format string, a ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", a...)
	os.Exit(code)
}
