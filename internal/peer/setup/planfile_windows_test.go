//go:build windows

package setup

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestReadPlanFileRefusesWhatOthersControl(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	me := user.User.Sid.String()
	for name, c := range map[string]struct {
		sddl string
		safe bool
	}{
		"only me":                 {"O:" + me + "D:P(A;;FA;;;" + me + ")", true},
		"others can read":         {"O:" + me + "D:P(A;;FA;;;" + me + ")(A;;FR;;;BU)", true},
		"system and admins":       {"O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)", true},
		"users can write":         {"O:" + me + "D:P(A;;FA;;;" + me + ")(A;;0x1301bf;;;AU)", false},
		"everyone can write":      {"O:" + me + "D:P(A;;FA;;;WD)", false},
		"another user's file":     {"O:BUD:P(A;;FA;;;" + me + ")", false},
		"no access list whatever": {"O:" + me, false},
	} {
		t.Run(name, func(t *testing.T) {
			sd, err := windows.SecurityDescriptorFromString(c.sddl)
			if err != nil {
				t.Fatal(err)
			}
			err = checkPlanSecurity("plan.json", sd)
			if c.safe && err != nil || !c.safe && !errors.Is(err, ErrPlanFileUnsafe) {
				t.Errorf("checkPlanSecurity = %v, safe %t", err, c.safe)
			}
		})
	}
}

func TestReadPlanFileRefusesAHardLink(t *testing.T) {
	dir := t.TempDir()
	plan, link := filepath.Join(dir, "plan.json"), filepath.Join(dir, "link.json")
	planFile(t, testEnv(t, dir, nil, nil), plan)
	if err := os.Link(plan, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPlanFile(link); !errors.Is(err, ErrPlanFileUnsafe) {
		t.Errorf("ReadPlanFile(hard link) = %v, want a refusal", err)
	}
}
