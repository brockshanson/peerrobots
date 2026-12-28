package savedvars

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

var (
	path   = Value{Name: "Path", Text: `%GOPATH%\bin;C:\x`, Expand: true}
	gopath = Value{Name: "GoPath", Text: `%ROOT%\go`, Expand: true}
	root   = Value{Name: "ROOT", Text: `C:\r`}
	key    = Value{Name: "OPENAI_API_KEY", Text: "k1"}
	url    = Value{Name: "MY_URL", Text: `https://%openai_api_key%@%USERNAME%`, Expand: true}
)

func mustMove(t *testing.T, r Registry) {
	t.Helper()
	if err := r.Move(`C:\p s\peer-setup.exe`); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyWhatPathNeedsStays(t *testing.T) {
	f := NewFake(path, gopath, root, key, url, Value{Name: "temp", Text: `C:\t`})
	r := f.Registry()
	err := r.Check()
	if err == nil || !strings.Contains(err.Error(), "MY_URL, OPENAI_API_KEY. To move them out of reach, run once: peer-setup windows") || strings.Contains(err.Error(), "k1") {
		t.Fatalf("before: %v", err)
	}
	mustMove(t, r)
	if got := names(f.Saved()); !slices.Equal(got, []string{"GoPath", "Path", "ROOT", "temp"}) {
		t.Errorf("left behind: %v", got)
	}
	if err := r.Check(); err != nil {
		t.Errorf("after: %v", err)
	}
	if got, _ := find(f.Session(), "MY_URL"); got.Text != "https://k1@%USERNAME%" || !got.Expand {
		t.Errorf("in this session: %+v", got)
	}
	if got, _ := find(f[startKey], startName); got.Text != `"C:\p s\peer-setup.exe" windows --sign-in` {
		t.Errorf("at sign-in: %+v", got)
	}
}

func TestAnAccountWithNothingToMoveNeedsNoSetup(t *testing.T) {
	f := NewFake(path)
	if err := f.Registry().Check(); err != nil {
		t.Error(err)
	}
	mustMove(t, f.Registry())
	if len(f) != 2 {
		t.Errorf("moving nothing changed something: %v", f)
	}
	if err := (Registry{}).Check(); err != nil {
		t.Errorf("off Windows: %v", err)
	}
}

func TestCheckRefusesWhatItCannotRuleOut(t *testing.T) {
	const user, apps = "(A;OICI;KA;;;S-1-5-21-1-2-3-1001)", "(A;OICI;KR;;;AC)"
	for sddl, refused := range map[string]bool{
		"D:P" + user:                                   false,
		"D:P" + user + "(D;OICI;KR;;;AC)":              false,
		"O:SYG:SYD:" + user + "(A;OICIID;KR;;;RC)":     false,
		"D:P" + user + apps:                            true,
		"O:SYG:S-1-5-32-544D:AI" + user + apps:         true,
		"D:AI" + user + "(A;OICIID;KR;;;AC)":           true,
		"D:" + user + "(A;;KR;;;S-1-15-2-2)":           true,
		"D:" + user + "(OA;;KR;;;AC)":                  true,
		"D:" + user + `(XA;;KR;;;AC;(@User.x == "y"))`: true,
		"O:SYG:SYD:" + user + "S:(ML;;NW;;;LW)":        true,
		"D:NO_ACCESS_CONTROL":                          true,
		"":                                             true,
	} {
		for _, k := range []string{sessionKey, storeKey} {
			r := NewFake().Registry()
			r.Access = func(at string) (string, bool, error) { return sddl, at == k, nil }
			if err := r.Check(); (err != nil) != refused {
				t.Errorf("%s with %q: %v", k, sddl, err)
			}
		}
	}
	r := NewFake().Registry()
	r.Access = func(string) (string, bool, error) { return "", false, errors.New("refused") }
	if r.Check() == nil {
		t.Error("permissions that peer could not read count as closed")
	}
	r = NewFake().Registry()
	r.List = func(string) ([]Value, error) { return nil, errors.New("refused") }
	if r.Check() == nil {
		t.Error("variables that peer could not read count as none")
	}
	r = NewFake(key, url, root, gopath, Value{Name: "Z"}).Registry()
	if err := r.Check(); !strings.Contains(err.Error(), "GoPath, MY_URL, OPENAI_API_KEY and 2 more.") {
		t.Error(err)
	}
}

func TestRestoreLeavesTheAccountAsItWas(t *testing.T) {
	f := NewFake(path, key, url)
	saved, session := slices.Clone(f.Saved()), slices.Clone(f.Session())
	r := f.Registry()
	mustMove(t, r)
	mustMove(t, r)
	if err := r.Restore(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.Saved(), saved) || !slices.Equal(f.Session(), session) || len(f[startKey]) != 0 {
		t.Errorf("after undo: %v", f)
	}
	if moved, _ := r.Moved(); len(moved) != 0 {
		t.Errorf("still kept: %v", moved)
	}
	if err := r.Restore(); err != nil {
		t.Errorf("a second undo: %v", err)
	}
}

func TestANewerValueWins(t *testing.T) {
	newer := Value{Name: key.Name, Text: "k2"}
	f := NewFake(key)
	r := f.Registry()
	mustMove(t, r)
	r.Set(savedKey, newer)
	if r.Check() == nil {
		t.Error("a variable saved again is not noticed")
	}
	f[sessionKey] = nil
	if err := r.Refill(); err != nil || len(f.Session()) != 0 {
		t.Errorf("the sign-in put the old value over the new one: %v %v", err, f.Session())
	}
	mustMove(t, r)
	if got, _ := find(f.Session(), key.Name); got != newer {
		t.Errorf("moved again: %v", got)
	}
	r.Set(savedKey, Value{Name: key.Name, Text: "k3"})
	if err := r.Restore(); err != nil {
		t.Fatal(err)
	}
	if got, _ := find(f.Saved(), key.Name); got.Text != "k3" {
		t.Errorf("undo replaced the newer value: %v", got)
	}
}

func TestRefillAfterASignOut(t *testing.T) {
	f := NewFake(key, url)
	r := f.Registry()
	mustMove(t, r)
	want := slices.Clone(f.Session())
	f[sessionKey] = []Value{{Name: "USERNAME", Text: "me"}}
	if err := r.Refill(); err != nil || !slices.Equal(f.Session(), want) {
		t.Errorf("%v %v", err, f.Session())
	}
}

func TestMoveDeletesNothingUntilItsCopyIsSafe(t *testing.T) {
	for name, breakIt := range map[string]func(r *Registry){
		"the copy is refused":  func(r *Registry) { r.Set = func(string, Value) error { return errors.New("refused") } },
		"the copy is not made": func(r *Registry) { r.Set = func(string, Value) error { return nil } },
		"the copy can be read by sandboxes": func(r *Registry) {
			real := r.Access
			r.Access = func(k string) (string, bool, error) {
				if k == storeKey {
					k = savedKey
				}
				return real(k)
			}
		},
		"the sign-in entry is refused": func(r *Registry) {
			real := r.Set
			r.Set = func(k string, v Value) error {
				if k == startKey {
					return errors.New("refused")
				}
				return real(k, v)
			}
		},
		"the session's list is refused": func(r *Registry) {
			real := r.Set
			r.Set = func(k string, v Value) error {
				if k == sessionKey {
					return errors.New("refused")
				}
				return real(k, v)
			}
		},
	} {
		f := NewFake(key)
		r := f.Registry()
		breakIt(&r)
		if err := r.Move("p"); err == nil || !slices.Equal(f.Saved(), []Value{key}) {
			t.Errorf("%s: %v, left %v", name, err, f.Saved())
		}
	}
	f := NewFake(Value{Name: "UserName", Text: "other"})
	if err := f.Registry().Move("p"); err == nil || len(f.Saved()) != 1 || f.Session()[0].Text != "me" {
		t.Errorf("moved over a variable that Windows sets: %v %v", err, f)
	}
}

func TestReferencesInACircleEnd(t *testing.T) {
	f := NewFake(Value{Name: "A", Text: "%B%", Expand: true}, Value{Name: "B", Text: "%A%", Expand: true})
	mustMove(t, f.Registry())
}
