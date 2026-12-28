// Package savedvars keeps the environment variables saved for a Windows
// account out of reach of sandboxed commands.
//
// Windows saves them in HKEY_CURRENT_USER\Environment, which every app
// container may read. Codex and agy run commands in app containers and have no
// setting that refuses it. The key cannot be closed to them: PowerShell always
// reads it as it starts, and stops when it is refused.
//
// So Move takes the variables out of that key and keeps them in one of peer's
// own, which app containers cannot read. Windows also has a list for the
// current session, which they cannot read either and which every new program's
// environment includes. That list is empty after a sign-out, so Refill copies
// the variables into it at each sign-in. All measured 2026-12-24 on Windows 11.
//
// Path and what it refers to stay. Windows fills in Path before it reads the
// session's list, and Path shows those values to commands anyway.
package savedvars

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Command is what a person runs to move the variables. Undo moves them back.
const (
	Command    = "peer-setup windows"
	Undo       = Command + " --undo"
	SignInFlag = "--sign-in"
)

const (
	savedKey   = `Environment`
	sessionKey = `Volatile Environment`
	storeKey   = `Software\PeerRobotsSavedVariables`
	startKey   = `Software\Microsoft\Windows\CurrentVersion\Run`
	startName  = "PeerRobots saved variables"
)

// Value is one variable. Expand is set when Windows fills in %NAME% in it.
type Value struct {
	Name, Text string
	Expand     bool
}

// Registry is the part of HKEY_CURRENT_USER that this package needs. Tests
// replace it. Access gives a key's access list as SDDL text, List is empty for a
// missing key, and Changed tells programs such as Explorer to read them again.
// Set never makes the session's key: one made here would outlive the session.
type Registry struct {
	Access  func(key string) (sddl string, exists bool, err error)
	List    func(key string) ([]Value, error)
	Set     func(key string, v Value) error
	Remove  func(key, name string) error
	Drop    func(key string) error
	Changed func()
}

var ordinary = []string{"Path", "TEMP", "TMP", "PSModulePath", "OneDrive", "OneDriveConsumer", "OneDriveCommercial"}

var (
	accessList = regexp.MustCompile(`^(?:O:[A-Z0-9-]+)?(?:G:[A-Z0-9-]+)?D:[A-Z]*((?:\([^()]*\))*)$`)
	oneEntry   = regexp.MustCompile(`\([^()]*\)`)
	appSID     = regexp.MustCompile(`^(AC|S-1-15-[0-9-]+)$`)
	reference  = regexp.MustCompile(`%[^%=]+%`)
)

func find(values []Value, name string) (Value, bool) {
	i := slices.IndexFunc(values, func(v Value) bool { return strings.EqualFold(v.Name, name) })
	if i < 0 {
		return Value{}, false
	}
	return values[i], true
}

func names(values []Value) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = v.Name
	}
	slices.Sort(out)
	return out
}

func toMove(saved []Value) []Value {
	stays := map[string]bool{}
	var keep func(name string)
	keep = func(name string) {
		v, ok := find(saved, name)
		if !ok || stays[v.Name] {
			return
		}
		stays[v.Name] = true
		if v.Expand {
			for _, ref := range reference.FindAllString(v.Text, -1) {
				keep(strings.Trim(ref, "%"))
			}
		}
	}
	for _, name := range ordinary {
		keep(name)
	}
	return slices.DeleteFunc(slices.Clone(saved), func(v Value) bool { return stays[v.Name] })
}

func (r Registry) closed(key string) error {
	fail := func(why string) error { return fmt.Errorf(`HKEY_CURRENT_USER\%s: %s`, key, why) }
	sddl, exists, err := r.Access(key)
	if err != nil {
		return fail(err.Error())
	}
	if !exists {
		return nil
	}
	m := accessList.FindStringSubmatch(sddl)
	if m == nil {
		return fail("its permissions have a form that peer does not know")
	}
	for _, entry := range oneEntry.FindAllString(m[1], -1) {
		f := strings.Split(strings.Trim(entry, "()"), ";")
		if len(f) != 6 {
			return fail("its permissions have a form that peer does not know")
		}
		if !strings.HasSuffix(f[0], "D") && appSID.MatchString(f[5]) {
			return fail("sandboxed programs can read it")
		}
	}
	return nil
}

// Exposed names the saved variables that Move would take out of reach.
func (r Registry) Exposed() ([]string, error) {
	if r.List == nil {
		return nil, nil
	}
	saved, err := r.List(savedKey)
	return names(toMove(saved)), err
}

// Moved names the variables that peer keeps.
func (r Registry) Moved() ([]string, error) {
	if r.List == nil {
		return nil, nil
	}
	kept, err := r.List(storeKey)
	return names(kept), err
}

// Check refuses while a sandboxed command could read a saved variable.
func (r Registry) Check() error {
	if r.List == nil {
		return nil
	}
	exposed, err := r.Exposed()
	for _, key := range []string{sessionKey, storeKey} {
		if err == nil {
			err = r.closed(key)
		}
	}
	if err != nil {
		return fmt.Errorf("peer could not check who can read the variables saved for your Windows account: %w", err)
	}
	if len(exposed) == 0 {
		return nil
	}
	list := strings.Join(exposed[:min(3, len(exposed))], ", ")
	if more := len(exposed) - 3; more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}
	return fmt.Errorf("a command could read variables saved for your Windows account: %s. To move them out of reach, run once: %s", list, Command)
}

// Move takes the variables out of reach. A copy is in place before anything is
// deleted, so it is safe to stop and to run again. program is peer-setup.
func (r Registry) Move(program string) error {
	if r.List == nil {
		return errors.New("this is not Windows")
	}
	if strings.Contains(program, `"`) {
		return fmt.Errorf("peer-setup cannot start at sign-in from %s", program)
	}
	saved, err := r.List(savedKey)
	if err != nil {
		return err
	}
	kept, err := r.List(storeKey)
	if err != nil {
		return err
	}
	session, err := r.List(sessionKey)
	if err != nil {
		return err
	}
	if err := r.closed(sessionKey); err != nil {
		return err
	}
	move := toMove(saved)
	for _, v := range move {
		_, ours := find(kept, v.Name)
		if _, taken := find(session, v.Name); taken && !ours {
			return fmt.Errorf("Windows sets %s itself in each session, so peer cannot move yours. Remove it from your saved variables first", v.Name)
		}
	}
	for _, v := range move {
		if err := r.Set(storeKey, v); err != nil {
			return err
		}
	}
	if err := r.closed(storeKey); err != nil {
		return err
	}
	if kept, err = r.List(storeKey); err != nil {
		return err
	}
	for _, v := range move {
		if got, ok := find(kept, v.Name); !ok || got.Text != v.Text || got.Expand != v.Expand {
			return fmt.Errorf("the copy of %s is not the same as the original", v.Name)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	if err := r.Set(startKey, Value{Name: startName, Text: `"` + program + `" windows ` + SignInFlag}); err != nil {
		return err
	}
	if err := r.fill(kept, move); err != nil {
		return err
	}
	now, err := r.List(savedKey)
	if err != nil {
		return err
	}
	for _, v := range move {
		if still, ok := find(now, v.Name); ok && still == v {
			if err := r.Remove(savedKey, v.Name); err != nil {
				return err
			}
		}
	}
	r.Changed()
	return r.Check()
}

// Refill copies the variables into this session's list, at sign-in.
func (r Registry) Refill() error {
	if r.List == nil {
		return errors.New("this is not Windows")
	}
	kept, err := r.List(storeKey)
	if err != nil || len(kept) == 0 {
		return err
	}
	if err := r.fill(kept, nil); err != nil {
		return err
	}
	r.Changed()
	return nil
}

func (r Registry) fill(kept, moving []Value) error {
	if err := r.closed(sessionKey); err != nil {
		return err
	}
	saved, err := r.List(savedKey)
	if err != nil {
		return err
	}
	for _, v := range kept {
		_, newer := find(saved, v.Name)
		if _, ok := find(moving, v.Name); newer && !ok {
			continue
		}
		if err := r.Set(sessionKey, inSession(v, kept)); err != nil {
			return err
		}
	}
	return nil
}

func inSession(v Value, kept []Value) Value {
	for range len(kept) {
		if !v.Expand {
			break
		}
		v.Text = reference.ReplaceAllStringFunc(v.Text, func(ref string) string {
			if other, ok := find(kept, strings.Trim(ref, "%")); ok && !strings.EqualFold(other.Name, v.Name) {
				return other.Text
			}
			return ref
		})
	}
	return v
}

// Restore puts the variables back. One that was saved again since keeps its newer value.
func (r Registry) Restore() error {
	if r.List == nil {
		return errors.New("this is not Windows")
	}
	kept, err := r.List(storeKey)
	if err != nil {
		return err
	}
	saved, err := r.List(savedKey)
	if err != nil {
		return err
	}
	for _, v := range kept {
		if _, newer := find(saved, v.Name); newer {
			continue
		}
		if err := r.Set(savedKey, v); err != nil {
			return err
		}
	}
	if saved, err = r.List(savedKey); err != nil {
		return err
	}
	session, err := r.List(sessionKey)
	if err != nil {
		return err
	}
	for _, v := range kept {
		if _, ok := find(saved, v.Name); !ok {
			return fmt.Errorf("%s was not put back", v.Name)
		}
		if now, ok := find(session, v.Name); ok && now == inSession(v, kept) {
			if err := r.Remove(sessionKey, v.Name); err != nil {
				return err
			}
		}
	}
	if err := r.Remove(startKey, startName); err != nil {
		return err
	}
	if err := r.Drop(storeKey); err != nil {
		return err
	}
	r.Changed()
	return nil
}
