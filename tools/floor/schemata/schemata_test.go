package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

const fixtureMain = `package main

import (
	"errors"
	"fmt"
	"strings"
)

type box[T any] struct{ v T }

func (b *box[T]) get(_ int) T { return b.v }

func pair[K comparable, V any](k K, v V) string { return fmt.Sprint(k, "=", v) }

func join(_ string, _ int, parts ...string) (out string, err error) {
	defer func() { out += "!" }()
	out, sep := "", ","
	for i, p := range parts {
		if i > 0 {
			out += sep
		}
		out += p
	}
	return
}

func safe() (msg string) {
	defer rescue(&msg)
	panic("boom")
}

func rescue(msg *string) {
	if r := recover(); r != nil {
		*msg = fmt.Sprint("saved ", r)
	}
}

var table = map[string]int{"a": 1, "b": 2}

var limits = []struct{ n int }{
	{10},
	{20},
}

const ceiling = 7

func unnamed(int, string) int { return 4 }

func shout(s string) string { return strings.ToUpper(s) }

func fail() error { return errors.New("nope") }

func main() {
	b := &box[int]{v: 41}
	s, _ := join("x", 0, "p", "q", "r")
	fmt.Println(b.get(0), pair("k", 2), s, safe(), table["b"], limits[1].n, ceiling, shout("hi"), fail(), unnamed(1, ""))
}
`

var fixtureMutants = []struct{ name, find, replace, reason string }{
	{"generic method", "return b.v }", "var zero T; return zero }", ""},
	{"generic function", `fmt.Sprint(k, "=", v) }`, `fmt.Sprint(v, "=", k) }`, ""},
	{"results shared with the body's scope", "if i > 0 {", "if i > 1 {", ""},
	{"same function again", `out += p`, `out = p`, ""},
	{"unnamed parameters", "return 4", "return 5", ""},
	{"variable", `"b": 2}`, `"b": 3}`, ""},
	{"variable over several lines", "{20},", "{21},", ""},
	{"main itself", `join("x", 0, "p"`, `join("x", 0, "z"`, ""},
	{"recover one call deeper", `"saved "`, `"lost "`, "calls recover directly"},
	{"constant", "const ceiling = 7", "const ceiling = 8", "changes a declaration outside a function body"},
	{"signature", "func shout(s string) string {", "func shout(s string) (r string) {", "changes a function signature"},
	{"unused import", "strings.ToUpper(s)", "s", "does not type-check"},
	{"unused variable", `return errors.New("nope")`, `x := 1; return errors.New("nope")`, "does not type-check"},
	{"syntax", "return b.v }", "return b.v ", "does not parse"},
	{"side effect", "var table = map", "var table = effect(); func effect() map[string]int { return nil }; var _ = map", "changes the set of declarations"},
}

func goCommand(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fixtureModule(t *testing.T, source string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "go.mod"), "module example.com/fixture\n\ngo 1.24\n")
	write(t, filepath.Join(root, "main.go"), source)
	return root
}

func rewrite(t *testing.T, root string, entries []entry) response {
	t.Helper()
	in, err := json.Marshal(request{Root: root, BuildRoot: root, Out: t.TempDir(), Go: "go", Entries: entries})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(bytes.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	var r response
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func runAs(t *testing.T, binary, id string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "zzmutant-"+id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(dir, "fixture.exe")
	if err := os.WriteFile(at, data, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(at).CombinedOutput()
	if err != nil {
		t.Fatalf("mutant %s: %v\n%s", id, err, out)
	}
	return string(out)
}

func TestOneBuildBehavesLikeEachMutantBuiltAlone(t *testing.T) {
	root := fixtureModule(t, fixtureMain)
	var entries []entry
	for i, m := range fixtureMutants {
		entries = append(entries, entry{ID: i, File: "main.go", Find: m.find, Replace: m.replace})
	}
	r := rewrite(t, root, entries)
	shared := filepath.Join(t.TempDir(), "shared.exe")
	goCommand(t, root, "build", "-overlay", r.Overlay, "-o", shared, ".")
	original := goCommand(t, root, "run", ".")
	if got := runAs(t, shared, "none"); got != original {
		t.Fatalf("with no mutant chosen = %q, want the original's %q", got, original)
	}
	for i, m := range fixtureMutants {
		t.Run(m.name, func(t *testing.T) {
			if r.Entries[i].ID != i || r.Entries[i].Reason != m.reason {
				t.Fatalf("verdict = %+v, want reason %q", r.Entries[i], m.reason)
			}
			if (r.Entries[i].CompileError != "") != (m.reason == "does not type-check" || m.reason == "does not parse") {
				t.Fatalf("compile error = %q for reason %q", r.Entries[i].CompileError, m.reason)
			}
			if m.reason != "" {
				return
			}
			alone := fixtureModule(t, strings.Replace(fixtureMain, m.find, m.replace, 1))
			want := goCommand(t, alone, "run", ".")
			if want == original {
				t.Fatalf("the fixture's mutant changes nothing: %q", want)
			}
			if got := runAs(t, shared, strconv.Itoa(i)); got != want {
				t.Fatalf("shared build = %q, built alone = %q", got, want)
			}
		})
	}
}

func TestLineNumbersSurviveTheRewrite(t *testing.T) {
	const source = `package main

import (
	"fmt"
	"runtime"
)

func where() int { _, _, line, _ := runtime.Caller(1); return line }

var list = []int{
	1,
}

func f() int {
	n := list[0]
	return n * where()
}

func main() { fmt.Println(f(), where()) }
`
	root := fixtureModule(t, source)
	r := rewrite(t, root, []entry{
		{ID: 1, File: "main.go", Find: "\t1,\n", Replace: "\t2,\n"},
		{ID: 2, File: "main.go", Find: "n * where()", Replace: "-n * where()"},
	})
	shared := filepath.Join(t.TempDir(), "shared.exe")
	goCommand(t, root, "build", "-overlay", r.Overlay, "-o", shared, ".")
	for id, want := range map[string]string{"none": "16 19\n", "1": "32 19\n", "2": "-16 19\n"} {
		if got := runAs(t, shared, id); got != want {
			t.Errorf("mutant %s prints %q, want %q", id, got, want)
		}
	}
}

func TestTheGoShimBuildsThisModulesCommandsAsTheMutant(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the floor runs on macOS and Linux")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const source = "package main\n\nfunc main() { println(value()) }\n\nfunc value() int { return 1 }\n"
	for _, slot := range []string{"slot-0", "slot-1"} {
		write(t, filepath.Join(base, slot, "repo", "go.mod"), "module example.com/fixture\n\ngo 1.24\n")
		write(t, filepath.Join(base, slot, "repo", "cmd", "tool", "main.go"), source)
	}
	tree := filepath.Join(base, "slot-0", "repo")
	r := rewrite(t, tree, []entry{{ID: 5, File: "cmd/tool/main.go", Find: "return 1", Replace: "return 2"}})
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	config, err := json.Marshal(shimConfig{Go: goBin, Tree: tree, Overlay: r.Overlay, Checkouts: base})
	if err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(base, "shared-build")
	write(t, filepath.Join(shared, "shim.json"), string(config))
	tool := filepath.Join(shared, "schemata")
	goCommand(t, ".", "build", "-o", tool, ".")
	for _, name := range []string{"GOOS", "GOARCH", "GOFLAGS", "CGO_ENABLED", "GOWORK"} {
		t.Setenv(name, "")
	}

	shim := func(run, dir string, args ...string) string {
		t.Helper()
		path := filepath.Join(shared, "run", run, "bin", "go")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(tool, path); err != nil && !os.IsExist(err) {
			t.Fatal(err)
		}
		cmd := exec.Command(path, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: go %v: %v\n%s", run, args, err, out)
		}
		return string(out)
	}
	work := filepath.Join(base, "slot-1", "repo", "cmd", "tool")
	for run, want := range map[string]string{"r0": "1\n", "m5-r1": "2\n", "m6-r2": "1\n"} {
		out := filepath.Join(t.TempDir(), "tool")
		shim(run, work, "build", "-o", out, ".")
		got, err := exec.Command(out).CombinedOutput()
		if err != nil || string(got) != want {
			t.Errorf("%s built a program printing %q (%v), want %q", run, got, err, want)
		}
	}
	if got := shim("m5-r1", work, "run", "."); got != "1\n" {
		t.Errorf("go run through the shim prints %q", got)
	}
	out := filepath.Join(t.TempDir(), "tool")
	shim("m5-r1", work, "build", "-trimpath", "-o", out, ".")
	if _, err := os.Stat(out + selectorSuffix); !os.IsNotExist(err) {
		t.Errorf("a build with other flags was answered by the shim: %v", err)
	}
}
