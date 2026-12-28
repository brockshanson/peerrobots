package pluginpkg

import "testing"

func TestParseInstalledNeverGuessesEnablement(t *testing.T) {
	const id = "peer@peerrobots"
	cases := []struct {
		name    string
		format  string
		out     string
		want    Registration
		wantErr bool
	}{
		{"claude enabled", ListFormatClaudeArray,
			`[{"id":"peer@peerrobots","enabled":true}]`, RegistrationEnabled, false},
		{"claude disabled", ListFormatClaudeArray,
			`[{"id":"peer@peerrobots","enabled":false}]`, RegistrationDisabled, false},
		{"claude empty list is absent, not unknown", ListFormatClaudeArray,
			`[]`, RegistrationAbsent, false},
		{"claude another plugin only", ListFormatClaudeArray,
			`[{"id":"other@elsewhere","enabled":true}]`, RegistrationAbsent, false},
		{"claude row with no enabled key", ListFormatClaudeArray,
			`[{"id":"peer@peerrobots"}]`, RegistrationUnknown, false},
		{"codex enabled", ListFormatCodexObject,
			`{"installed":[{"pluginId":"peer@peerrobots","installed":true,"enabled":true}],"available":[]}`,
			RegistrationEnabled, false},
		{"codex installed but disabled", ListFormatCodexObject,
			`{"installed":[{"pluginId":"peer@peerrobots","installed":true,"enabled":false}],"available":[]}`,
			RegistrationDisabled, false},
		{"codex empty", ListFormatCodexObject,
			`{"installed":[],"available":[]}`, RegistrationAbsent, false},
		{"codex row claiming not installed", ListFormatCodexObject,
			`{"installed":[{"pluginId":"peer@peerrobots","installed":false,"enabled":true}]}`,
			RegistrationAbsent, false},
		// Both CLIs write progress text to the same stream as their JSON
		// under CombinedOutput; a leading banner is not a reason to call
		// the host unparseable.
		{"leading progress text is tolerated", ListFormatClaudeArray,
			"Adding marketplace…\n[{\"id\":\"peer@peerrobots\",\"enabled\":true}]",
			RegistrationEnabled, false},
		{"garbage is unknown AND an error", ListFormatClaudeArray,
			`not json at all`, RegistrationUnknown, true},
		{"an unknown format is an error, never a default", "some-future-host",
			`[]`, RegistrationUnknown, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseInstalled(tc.format, []byte(tc.out), id)
			if got != tc.want {
				t.Errorf("registration = %q, want %q", got, tc.want)
			}
			if (err != nil) != tc.wantErr {
				t.Errorf("error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestInstallersOnlyDescribeHostsSomebodyMeasured(t *testing.T) {
	for id, inst := range Installers {
		if _, ok := Surfaces[id]; !ok {
			t.Errorf("Installers has %q with no matching Surfaces entry", id)
		}
		if inst.MarketplaceName == "" || inst.PluginName == "" {
			t.Errorf("%s: an installer with no plugin identity cannot address anything", id)
		}
		if inst.MarketplaceRootRel == "" {
			t.Errorf("%s: MarketplaceRootRel is empty; \".\" is the way to say \"the bridge directory itself\"", id)
		}
		if inst.ListFormat == "" {
			t.Errorf("%s: no ListFormat, so nothing can read what this host reports", id)
		}
		if !containsToken(inst.MarketplaceAdd, MarketplaceRootPlaceholder) {
			t.Errorf("%s: MarketplaceAdd never names the marketplace root", id)
		}
		if !containsToken(inst.Install, PluginIDPlaceholder) {
			t.Errorf("%s: Install never names the plugin id", id)
		}
	}
	if _, ok := Installers["agy"]; ok {
		t.Error("agy gained an install verb; if it was MEASURED this test should be updated deliberately, and if it was guessed it must be removed")
	}
}

func TestEveryRegisteringHostCanBeUnRegistered(t *testing.T) {
	for id, inst := range Installers {
		if len(inst.MarketplaceAdd) > 0 && len(inst.MarketplaceRemove) == 0 {
			t.Errorf("%s: this table can ADD a marketplace and not remove one, which is exactly sample0145. "+
				"Measure the removal verb or drop the add.", id)
		}
		if len(inst.Install) > 0 && len(inst.Uninstall) == 0 {
			t.Errorf("%s: this table can INSTALL and not uninstall, which is exactly sample0145. "+
				"Measure the removal verb or drop the install.", id)
		}
		if len(inst.Uninstall) > 0 && !containsToken(inst.Uninstall, PluginIDPlaceholder) {
			t.Errorf("%s: Uninstall never names the plugin id, so it would address whatever the host defaults to", id)
		}
		if len(inst.MarketplaceRemove) > 0 && !containsToken(inst.MarketplaceRemove, MarketplaceNamePlaceholder) {
			t.Errorf("%s: MarketplaceRemove never names the marketplace, so it cannot address one whose root is gone", id)
		}
	}
}

func TestUninstallArgvIsTheMeasuredArgv(t *testing.T) {
	want := map[string][2][]string{
		"claude": {
			{"plugin", "uninstall", "peer@peerrobots", "--scope", "user"},
			{"plugin", "marketplace", "remove", "peerrobots"},
		},
		"codex": {
			{"plugin", "remove", "peer@peerrobots"},
			{"plugin", "marketplace", "remove", "peerrobots"},
		},
	}
	for id, pair := range want {
		inst, ok := Installers[id]
		if !ok {
			t.Fatalf("%s has no Installers entry; this test's premise is gone", id)
		}
		if got := inst.Args(inst.Uninstall, "/tmp/root"); !sameArgs(got, pair[0]) {
			t.Errorf("%s Uninstall = %v, measured %v", id, got, pair[0])
		}
		if got := inst.Args(inst.MarketplaceRemove, "/tmp/root"); !sameArgs(got, pair[1]) {
			t.Errorf("%s MarketplaceRemove = %v, measured %v", id, got, pair[1])
		}
	}
}

func sameArgs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func containsToken(args []string, token string) bool {
	for _, a := range args {
		if a == token {
			return true
		}
	}
	return false
}

func TestArgsSubstitutesBothPlaceholders(t *testing.T) {
	inst := Installers["claude"]
	got := inst.Args(inst.MarketplaceAdd, "/tmp/root")
	if !containsToken(got, "/tmp/root") {
		t.Errorf("marketplace root not substituted: %v", got)
	}
	got = inst.Args(inst.Install, "/tmp/root")
	if !containsToken(got, "peer@peerrobots") {
		t.Errorf("plugin id not substituted: %v", got)
	}
	got = inst.Args(inst.MarketplaceRemove, "/tmp/root")
	if !containsToken(got, "peerrobots") {
		t.Errorf("marketplace name not substituted: %v", got)
	}
	every := inst.Args(inst.MarketplaceAdd, "/tmp/root")
	every = append(every, inst.Args(inst.Install, "/tmp/root")...)
	every = append(every, inst.Args(inst.Uninstall, "/tmp/root")...)
	every = append(every, inst.Args(inst.MarketplaceRemove, "/tmp/root")...)
	for _, a := range every {
		if a == MarketplaceRootPlaceholder || a == PluginIDPlaceholder || a == MarketplaceNamePlaceholder {
			t.Errorf("an unsubstituted placeholder survived into an argument vector: %q", a)
		}
	}
}
