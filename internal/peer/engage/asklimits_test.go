package engage

import (
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestAskLimitsSaysWhatAnAskStartsWith(t *testing.T) {
	for name, tc := range map[string]struct {
		cannot, own, open bool
		policy            map[string]string
		want              string
	}{
		"the project":           {want: "project"},
		"policy opens it":       {policy: map[string]string{"read": "anything"}},
		"policy narrows it":     {policy: map[string]string{"read": "worktree"}, want: "worktree"},
		"policy over its own":   {own: true, policy: map[string]string{"read": "anything"}},
		"seat cannot":           {cannot: true},
		"writes are not held":   {open: true},
		"nor under a policy":    {open: true, policy: map[string]string{"read": "worktree"}},
		"seat cannot hold them": {cannot: true, policy: map[string]string{"read": "worktree"}},
	} {
		dir := t.TempDir()
		getenv := func(key string) string {
			if key == "XDG_CONFIG_HOME" || key == "APPDATA" {
				return filepath.Join(dir, "config")
			}
			return ""
		}
		if tc.policy != nil {
			writePolicy(t, getenv, tc.policy)
		}
		l := &projectLauncher{roleLauncher: newRoleLauncher(t), cannot: tc.cannot, own: tc.own}
		if tc.open {
			l.honour = map[fence.Slat]bool{fence.SlatFS: true}
		}
		got, granted, err := AskLimits(getenv, l)
		if err != nil || got != tc.want || granted[fence.SlatFS].Mode != "worktree" {
			t.Errorf("%s: read limit %q, want %q (%v %v)", name, got, tc.want, granted[fence.SlatFS], err)
		}
	}
}
