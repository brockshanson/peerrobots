package engage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

const (
	searchRole    = "researcher"
	longestAnswer = 64 << 10
)

var searchSeats = []struct{ name, provider string }{{"gemini", "Google"}, {"codex", "OpenAI"}}

type searchHome struct{}

func withSearchHome(ctx context.Context, opts AskOptions) context.Context {
	return context.WithValue(ctx, searchHome{}, AskOptions{
		RegistryRoot: opts.RegistryRoot, BlobRoot: opts.BlobRoot, EnvelopeRoot: opts.EnvelopeRoot, LogDir: opts.LogDir, ScratchRoot: opts.ScratchRoot,
		SessionID: opts.SessionID, RunID: opts.RunID, BudgetGetenv: opts.BudgetGetenv, BudgetClock: opts.BudgetClock, startLease: opts.startLease,
	})
}

var openSearchSeat = func(name string) (driver.Launcher, string, string, error) {
	return askseat.ResolveLauncher(name, "", "", os.Getenv, io.Discard)
}

func lendSearch(launcher driver.Launcher) {
	if borrower, ok := launcher.(driver.SearchBorrower); ok {
		borrower.BorrowSearch(findSearcher)
	}
}

func findSearcher() (driver.SearchHelper, error) {
	researcher, err := role.Load("", searchRole)
	if err != nil {
		return driver.SearchHelper{}, err
	}
	var reasons []string
	for _, seat := range searchSeats {
		launcher, model, effort, err := openSearchSeat(seat.name)
		if err == nil {
			err = CheckAsk(AskOptions{Seat: seat.name, ModelRequested: model, EffortRequested: effort, Role: researcher, Stderr: io.Discard}, launcher)
		}
		if err == nil {
			err = signedIn(launcher)
		}
		if err != nil {
			reasons = append(reasons, seat.name+": "+searchReason(err))
			continue
		}
		return driver.SearchHelper{Seat: seat.name, Provider: seat.provider, Search: func(ctx context.Context, question string) (string, string, error) {
			return searchThrough(ctx, seat.name, researcher, question)
		}}, nil
	}
	return driver.SearchHelper{}, fmt.Errorf("GitHub's free plan has no web search, so peer asks Gemini or Codex to search, and neither can: %s", strings.Join(reasons, "; "))
}

func signedIn(launcher driver.Launcher) error {
	dir, err := os.MkdirTemp("", "peer-search-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ctx, cancel := context.WithTimeout(context.Background(), driver.SignInCheckTimeout)
	defer cancel()
	return driver.CheckSignIn(ctx, launcher, &driver.Engagement{Seat: launcher.Seat(), Turn: 1, Workdir: &dir, OwnScratch: true})
}

func searchReason(err error) string {
	var refusal *role.Refusal
	if errors.As(err, &refusal) {
		return refusal.Reason
	}
	return err.Error()
}

func searchThrough(ctx context.Context, seat string, researcher *role.Role, question string) (answer, id string, err error) {
	launcher, model, effort, err := openSearchSeat(seat)
	if err != nil {
		return "", "", err
	}
	opts, _ := ctx.Value(searchHome{}).(AskOptions)
	opts.Request, opts.Seat, opts.ModelRequested, opts.EffortRequested, opts.Role, opts.Stderr = question, seat, model, effort, researcher, io.Discard
	opts = normalizeAskOptions(opts)
	result, err := Ask(ctx, opts, launcher)
	if result != nil {
		id = result.DelegationID
	}
	if err != nil {
		return "", id, err
	}
	markSeen(opts.RegistryRoot, result.EngagementID)
	env := result.Envelope
	switch {
	case env == nil:
		return "", id, errors.New(seat + " gave no answer")
	case env.Status != envelope.StatusSuccess && env.Error != nil:
		return "", id, fmt.Errorf("%s: %s", seat, env.Error.Message)
	case env.Response == nil:
		return "", id, errors.New(seat + " gave no answer")
	}
	text, err := blob.ReadResponse(opts.BlobRoot, env.Response.SHA256, env.Response.BlobPath)
	return string(text[:min(len(text), longestAnswer)]), id, err
}

func markSeen(root, id string) {
	stamp := time.Now().UTC().Format(time.RFC3339)
	_, _ = registry.Update(root, id, func(row *registry.Row) error {
		if row.State.Terminal() {
			row.HarvestedAt = &stamp
		}
		return nil
	})
}
