package hidden

import (
	"path/filepath"
	"testing"
)

func TestPromiseAVariableThatMovesAPlaceHidesIt(t *testing.T) {
	for _, c := range []struct{ env, file string }{
		{"GH_CONFIG_DIR", "hosts.yml"},
		{"XDG_CONFIG_HOME", "gh/hosts.yml"}, {"XDG_CONFIG_HOME", "git/credentials"}, {"XDG_CONFIG_HOME", "pip/pip.conf"},
		{"XDG_CONFIG_HOME", "chromium/Default/Cookies"}, {"XDG_DATA_HOME", "keyrings/login.keyring"}, {"NPM_CONFIG_PREFIX", "etc/npmrc"},
	} {
		home, _ := world(t, "", nil)
		file := filepath.Join(home, "moved", c.file)
		write(t, file, "x")
		vars := map[string]string{"HOME": home, c.env: filepath.Join(home, "moved")}
		files, err := Load(func(k string) string { return vars[k] }, "linux")
		if err != nil {
			t.Fatal(err)
		}
		if files.Holds(file) == "" {
			t.Errorf("%s moves %s and it stays open", c.env, c.file)
		}
	}
}
