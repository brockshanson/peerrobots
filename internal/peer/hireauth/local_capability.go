package hireauth

import (
	"context"
	"path/filepath"
)

// CheckLocalCapability checks configured local prerequisites without executing
// Git, ledger, provider, or runner construction. It is not live availability.
func CheckLocalCapability(ctx context.Context, c Config) error {
	c, err := canonical(c)
	if err != nil {
		return err
	}
	_, err = localLedgerExecutable(ctx, c)
	return err
}

func localLedgerExecutable(ctx context.Context, c Config) (string, error) {
	d := deps(c)
	exe, e := d.LookPath("bd")
	if e != nil {
		return "", Refuse("hire_capability_unavailable")
	}
	exe, e = filepath.Abs(exe)
	if e != nil {
		return "", Refuse("hire_capability_unavailable")
	}
	exe, e = filepath.EvalSymlinks(exe)
	if e != nil {
		return "", Refuse("hire_capability_unavailable")
	}
	if e = CheckLedgerCapability(ctx, d.CleanRelease(), exe); e != nil {
		return "", e
	}
	return exe, nil
}
