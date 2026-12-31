package jobplaces

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func harmlessAt(t *testing.T, name, text string) bool {
	t.Helper()
	home, _ := buildWorld(t)
	put(t, filepath.Join(home, name), text)
	getenv := func(key string) string { return map[string]string{"HOME": home}[key] }
	return opensPath(Build(getenv, "linux", filepath.Join(home, "work", "app"), ""), filepath.Join(home, name))
}

func TestASettingsFileOpensOnlyWhenEverySettingIsKnown(t *testing.T) {
	for _, tc := range []struct{ name, plain, signIn string }{
		{".cargo/config.toml", "# mine\n[build]\njobs = 4\ntarget-dir = \"/t\"\n[target.x86_64-unknown-linux-gnu]\nlinker = \"clang\"\n[registries.corp]\nindex = \"sparse+https://corp.example/x/\"\n", "[env]\nCORP = \"x\"\n"},
		{".cargo/config", "[profile.release]\nlto = true\n", "[registries.corp]\nindex = \"https://ann:hunter2@corp.example/x\"\n"},
		{".m2/settings.xml", "<settings xmlns=\"http://maven.apache.org/x\"><localRepository>/r</localRepository></settings>", "<settings><servers><server><id>x</id><passphrase>hunter2</passphrase></server></servers></settings>"},
		{".m2/toolchains.xml", "<toolchains><toolchain><type>jdk</type></toolchain></toolchains>", "<toolchains><other>hunter2</other></toolchains>"},
		{".gradle/gradle.properties", "org.gradle.jvmargs=-Xmx2g -XX:MaxMetaspaceSize=512m\norg.gradle.parallel=true\n", "sonatypePass=hunter2\n"},
		{".gemrc", "gem: --no-document\n:sources:\n- https://rubygems.org/\n", ":sources:\n- https://ann:hunter2@gems.example/\n"},
		{".yarnrc", "registry \"https://registry.yarnpkg.com\"\n", "corp-login hunter2\n"},
		{".yarnrc.yml", "nodeLinker: node-modules\n", "npmScopes:\n  corp:\n    npmLogin: hunter2\n"},
		{".bunfig.toml", "[install]\nexact = true\n", "[install]\nregistry = { url = \"https://corp.example\", username = \"ann\" }\n"},
		{".tool-versions", "nodejs 22.1.0 20.0.0\npython 3.12.1\n", "nodejs = hunter2\n"},
		{".config/mise/config.toml", "[tools]\nnode = \"22\"\n\"npm:prettier\" = \"3\"\n[settings]\njobs = 2\n", "[env]\nCORP = \"hunter2\"\n"},
		{".config/uv/uv.toml", "offline = true\n[[index]]\nname = \"corp\"\nurl = \"https://pypi.example/simple\"\n", "[[index]]\nurl = \"https://ann:hunter2@pypi.example/simple\"\n"},
		{".config/pnpm/rc", "store-dir=/s\n", "//registry.example/:_login=hunter2\n"},
		{".config/go/env", "GOPROXY=https://proxy.golang.org,direct\nGOFLAGS=-mod=mod\n", "GOPROXY=https://ann:hunter2@go.example\n"},
	} {
		if !harmlessAt(t, tc.name, tc.plain) {
			t.Errorf("%s is closed without a sign-in", tc.name)
		}
		for _, text := range []string{tc.signIn, tc.plain + tc.signIn} {
			if harmlessAt(t, tc.name, text) {
				t.Errorf("%s is open with %q", tc.name, text)
			}
		}
	}
	for name, text := range map[string]string{
		".bundle/config": "---\nBUNDLE_JOBS: \"4\"\n",
		".condarc":       "auto_activate_base: false\n",
	} {
		if harmlessAt(t, name, text) {
			t.Errorf("%s is open", name)
		}
	}
}

func TestASettingThatLooksLikeASignInClosesTheFile(t *testing.T) {
	for _, value := range []string{
		"https://conda.example/t/ab-1/x", "https://corp.example/pwd", "https://corp.example/key/x", "https://ann@corp.example/x", "https://ann:a/b@corp.example/x", "https://corp.example/x?key=1",
		"https://corp.example/abcdefghij0123456789", "https://corp.example/0a1b2c3d-0a1b-0a1b-0a1b-0a1b2c3d4e5f/x",
	} {
		if harmlessAt(t, ".config/pnpm/rc", "registry="+value+"\n") {
			t.Errorf("open with %s", value)
		}
	}
	for name, text := range map[string]string{
		"a continued line":  "org.gradle.jvmargs=-Xmx2g \\\n  hunter2\n",
		"an unfinished one": "org.gradle.jvmargs\n",
		"a big file":        strings.Repeat("org.gradle.parallel=true\n", maxSettings/20),
	} {
		if harmlessAt(t, ".gradle/gradle.properties", text) {
			t.Errorf("open with %s", name)
		}
	}
	for name, text := range map[string]string{".m2/settings.xml": "<settings hint=\"hunter2\"/>", ".gemrc": "gem: {corp: hunter2}\n"} {
		if harmlessAt(t, name, text) {
			t.Errorf("%s is open with %q", name, text)
		}
	}
}

func TestSignInsFindsTheSettingsOfEachInstalledTool(t *testing.T) {
	home, _ := buildWorld(t)
	closed := []string{
		".pyenv/versions/3.11.4/pip.conf", ".pyenv/versions/3.12.1/envs/one/pip.conf", ".pyenv/versions/3.12.1/envs/one/pip.ini",
		".pyenv/envs/two/.condarc", ".pyenv/etc/npmrc", ".pyenv/versions/node/22/lib/node_modules/npm/npmrc", ".pyenv/.pypirc", ".pyenv/x/.netrc", ".pyenv/x/.npmrc",
	}
	for _, name := range closed {
		put(t, filepath.Join(home, name), "index-url = https://ann:hunter2@pypi.example/simple")
	}
	put(t, filepath.Join(home, ".pyenv", "versions", "3.12.1", "lib", "site-packages", "x", "pip.conf"), "")
	put(t, filepath.Join(home, ".pyenv", "bin", "pip"), "")
	link(t, "/dev/null", filepath.Join(home, ".pyenv", "off", "pip.conf"))
	got, err := SignIns(filepath.Join(home, ".pyenv"))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, name := range closed {
		want = append(want, filepath.Join(home, name))
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got, err := SignIns(filepath.Join(home, closed[0])); err != nil || got != nil {
		t.Errorf("a file that was named itself: %q, %v", got, err)
	}
}
