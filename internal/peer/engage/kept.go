package engage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/seatstore"
)

func runChecked(ctx context.Context, launcher driver.Launcher, stderr io.Writer, promised fence.Profile, grant func() (fence.Profile, error), e *driver.Engagement, run func(context.Context) (*envelope.Envelope, error)) (*envelope.Envelope, error) {
	env, err := run(ctx)
	kept, ok := launcher.(driver.KeptRunner)
	if !ok || err != nil || env == nil || env.Error == nil || !env.Error.ProviderNotStarted || ctx.Err() != nil {
		return env, err
	}
	problem := kept.CheckProblem()
	if problem == nil {
		return env, nil
	}
	unused := func(why error) (*envelope.Envelope, error) {
		env.Error.Message += fmt.Sprintf(". peer's kept copy could not be used either: %v", why)
		return env, nil
	}
	version, err := kept.UseKept()
	if errors.Is(err, seatstore.ErrNoKept) {
		return env, nil
	}
	if err != nil {
		return unused(err)
	}
	granted, err := grant()
	if err != nil {
		return unused(err)
	}
	if slat, weaker := weakerThan(granted, promised); weaker {
		return unused(fmt.Errorf("%s has a weaker %s limit", version, slat))
	}
	if err := driver.CheckSignIn(ctx, launcher, e); err != nil {
		if program := kept.Program(); program != "" && driver.SignInCode(err) == driver.SignInNotSignedIn {
			env.Error.Message += ". " + problem.SignedOut(version, program)
			return env, nil
		}
		return unused(err)
	}
	again, err := run(ctx)
	if err != nil {
		return again, err
	}
	if again == nil || again.Error != nil && again.Error.Code == driver.CodeLimitCheckFailed {
		return unused(errors.New("it did not pass its own check"))
	}
	again.LimitCheck = driver.LimitCheck(problem, version)
	ran := problem.RanOn(version)
	fmt.Fprintf(stderr, "peer: %s\n", ran)
	again.Warnings = append(again.Warnings, envelope.Warning{Code: envelope.WarningCodeKeptCopyUsed, Message: ran})
	return again, nil
}

func regrant(launcher driver.Launcher, row *registry.Row) func() (fence.Profile, error) {
	return func() (fence.Profile, error) {
		granted, err := launcher.Fence(row.FenceRequest)
		if row.Verb == "hire" {
			localLedgerGrant(row, granted)
		}
		return granted, err
	}
}

func weakerThan(granted, promised fence.Profile) (fence.Slat, bool) {
	for slat, want := range promised {
		got := granted[slat]
		if got.Mode != want.Mode || enforcementStrength(got.Enforcement) < enforcementStrength(want.Enforcement) {
			return slat, true
		}
		for _, half := range want.SubClaims {
			if !slices.ContainsFunc(got.SubClaims, func(c fence.SubClaim) bool {
				return c.Name == half.Name && c.Mode == half.Mode && enforcementStrength(c.Enforcement) >= enforcementStrength(half.Enforcement) && slices.Equal(c.Scope, half.Scope)
			}) {
				return slat, true
			}
		}
	}
	return "", false
}
