package savedvars

import (
	"slices"
	"strings"
)

// Fake is a registry in memory, for tests: the values of each key by name.
type Fake map[string][]Value

// NewFake has the given variables saved for the account.
func NewFake(saved ...Value) Fake {
	return Fake{savedKey: saved, sessionKey: {{Name: "USERNAME", Text: "me"}}}
}

func (f Fake) Saved() []Value   { return f[savedKey] }
func (f Fake) Session() []Value { return f[sessionKey] }

// Registry acts on f. Every key is closed to app containers but the saved variables' own.
func (f Fake) Registry() Registry {
	at := func(key, name string) int {
		return slices.IndexFunc(f[key], func(v Value) bool { return strings.EqualFold(v.Name, name) })
	}
	return Registry{
		Access: func(key string) (string, bool, error) {
			_, ok := f[key]
			if key == savedKey {
				return "D:P(A;;KA;;;SY)(A;;KR;;;AC)", ok, nil
			}
			return "D:P(A;;KA;;;SY)", ok, nil
		},
		List: func(key string) ([]Value, error) { return slices.Clone(f[key]), nil },
		Set: func(key string, v Value) error {
			if i := at(key, v.Name); i >= 0 {
				f[key][i] = v
			} else {
				f[key] = append(f[key], v)
			}
			return nil
		},
		Remove: func(key, name string) error {
			if i := at(key, name); i >= 0 {
				f[key] = slices.Delete(slices.Clone(f[key]), i, i+1)
			}
			return nil
		},
		Drop:    func(key string) error { delete(f, key); return nil },
		Changed: func() {},
	}
}
