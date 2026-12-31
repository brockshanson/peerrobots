package main

import (
	"cmp"
	"context"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/doctor"
	claudedriver "github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

const doctorCheckWait = 2 * time.Minute

type rehearse func(ctx context.Context, verb, seat string) (held []selfcheck.Limit, note string, err error)

func rehearseSeat(ctx context.Context, verb, seat string) ([]selfcheck.Limit, string, error) {
	resolve := askseat.ResolveLauncher
	if verb == "hire" {
		resolve = askseat.ResolveHireLauncher
	}
	launcher, model, _, err := resolve(seat, "", "", os.Getenv, io.Discard)
	if err != nil {
		return nil, "", err
	}
	return engage.RehearseChecks(ctx, os.Getenv, verb, launcher, model)
}

const cantHireClaude = "peer can't hire Claude here: "

var claudeHireBlocked = func(platform string) error { return claudedriver.HireBlocked(platform, os.Getenv) }

func doctorJobs(seat, platform string) (jobs []string) {
	if slices.Contains(askseat.AskSeats, seat) {
		jobs = append(jobs, "ask")
	}
	if slices.Contains(askseat.HireSeats, seat) && seats.HireRefusalFor(seat, platform) == nil {
		jobs = append(jobs, "hire")
	}
	return jobs
}

func selfCheckSeats(ctx context.Context, r *doctor.Report, run rehearse) {
	platform := doctorPlatform
	if platform == "" {
		platform = runtime.GOOS
	}
	ctx, cancel := context.WithTimeout(ctx, doctorCheckWait)
	defer cancel()
	var all sync.WaitGroup
	for i := range r.Seats {
		if s := &r.Seats[i]; s.Status == "ready" {
			jobs := doctorJobs(s.Seat, platform)
			if s.Seat == "claude" && slices.Contains(jobs, "hire") {
				if err := claudeHireBlocked(platform); err != nil {
					jobs = slices.DeleteFunc(jobs, func(j string) bool { return j == "hire" })
					s.Note = strings.TrimPrefix(s.Note+"; ", "; ") + cantHireClaude + err.Error()
				}
			}
			all.Go(func() { selfCheckSeat(ctx, s, jobs, run) })
		}
	}
	all.Wait()
	r.Ready = r.Ready && !slices.ContainsFunc(r.Seats, func(s doctor.Seat) bool { return s.SelfCheck != nil && s.SelfCheck.Problem != "" })
}

func selfCheckSeat(ctx context.Context, s *doctor.Seat, jobs []string, run rehearse) {
	held, notes, errs := make([][]selfcheck.Limit, len(jobs)), make([]string, len(jobs)), make([]error, len(jobs))
	var all sync.WaitGroup
	for i, verb := range jobs {
		all.Go(func() {
			held[i], notes[i], errs[i] = run(ctx, verb, s.Seat)
		})
	}
	all.Wait()
	c := &doctor.SelfCheck{Checked: []string{}, Jobs: []string{}, NotCovered: []string{}, CheckedAt: time.Now().UTC().Truncate(time.Second)}
	if doctorNow != nil {
		c.CheckedAt = doctorNow().UTC().Truncate(time.Second)
	}
	var both []selfcheck.Limit
	for i, verb := range jobs {
		c.Note = cmp.Or(c.Note, notes[i])
		switch {
		case errs[i] != nil:
			if c.Problem == "" {
				c.Problem = errs[i].Error()
			}
		case len(held[i]) == 0:
			c.NotCovered = append(c.NotCovered, verb)
		case len(c.Jobs) == 0:
			c.Jobs, both = append(c.Jobs, verb), held[i]
		default:
			c.Jobs = append(c.Jobs, verb)
			both = slices.DeleteFunc(both, func(l selfcheck.Limit) bool { return !slices.Contains(held[i], l) })
		}
	}
	c.Checked = append(c.Checked, limitWords(both)...)
	s.SelfCheck = c
	if c.Problem != "" {
		s.Status, s.Warning, s.Fix = "not ready", c.Problem, "peer doctor"
	}
}

func limitWords(held []selfcheck.Limit) (words []string) {
	has := func(l selfcheck.Limit) bool { return slices.Contains(held, l) }
	switch {
	case has(selfcheck.Files) && has(selfcheck.Writes):
		words = append(words, "files")
	case has(selfcheck.Writes):
		words = append(words, "file changes")
	}
	for _, l := range []struct {
		limit selfcheck.Limit
		word  string
	}{{selfcheck.Network, "network"}, {selfcheck.Services, "services"}, {selfcheck.Environment, "secrets"}, {selfcheck.Programs, "programs"}} {
		if has(l.limit) {
			words = append(words, l.word)
		}
	}
	return words
}

func selfCheckText(c *doctor.SelfCheck) string {
	if c.Problem != "" {
		return "stopped; see FIX"
	}
	names := map[string]string{"ask": "asks", "hire": "hires"}
	list := func(jobs []string) string {
		var out []string
		for _, j := range jobs {
			out = append(out, names[j])
		}
		return strings.Join(out, " and ")
	}
	day := c.CheckedAt.Local().Format(time.DateOnly)
	if len(c.Jobs) == 0 {
		return "peer doesn't check this agent here yet"
	}
	text := "checked: " + strings.Join(c.Checked, ", ") + " (" + day + ")"
	if len(c.NotCovered) > 0 {
		text += "; " + list(c.Jobs) + " only, " + list(c.NotCovered) + " not checked"
	}
	if c.Note != "" {
		text += "; " + c.Note
	}
	return text
}
