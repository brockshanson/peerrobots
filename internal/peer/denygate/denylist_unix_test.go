//go:build !windows

package denygate

import (
	"os"
	"strings"
	"syscall"
	"testing"
)

type ownedBy struct {
	os.FileInfo
	uid uint32
}

func (o ownedBy) Sys() any { return &syscall.Stat_t{Uid: o.uid} }

func TestTheDenyListMustBelongToRoot(t *testing.T) {
	cwd := realTempDir(t)
	testList(t, cwd+"\n")
	owner := uint32(0)
	denyListOwnership = func(info os.FileInfo) error { return checkDenyListOwnership(ownedBy{info, owner}) }
	if refusal := Check(cwd, nil); refusal == nil || refusal.Code != CodeGlob {
		t.Fatalf("root's list was not applied: %#v", refusal)
	}
	owner = 1000
	refusal := Check(cwd, nil)
	if refusal == nil || refusal.Code != CodeInvalid || !strings.Contains(refusal.Error(), "not owned by root") {
		t.Fatalf("another user's list was trusted: %#v", refusal)
	}
	if Inspect(cwd).Valid {
		t.Fatal("another user's list was reported as valid")
	}
}
