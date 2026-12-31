package selfcheck

import (
	"fmt"
	"runtime"

	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

type Problem struct {
	Verdict Verdict
	Limit   Limit
	Why     string
	Seat    string
	Version string
	Fix     string
}

var keptWords = map[Limit]string{
	Files:       "didn't keep this job away from your other files",
	Writes:      "didn't keep this job from changing files outside its folder",
	Network:     "didn't keep this job off the network",
	Services:    "didn't keep this job away from your other programs",
	Environment: "didn't keep saved secrets from this job",
	Programs:    "started programs that peer doesn't allow",
}

var seatNames = map[string]string{"codex": "Codex", "claude": "Claude", "gemini": "Gemini", "copilot": "Copilot"}

func SeatName(seat string) string {
	if name := seatNames[seat]; name != "" {
		return name
	}
	return "this agent"
}

func (p *Problem) program() string {
	name := SeatName(p.Seat)
	if p.Version != "" {
		name += " " + p.Version
	}
	return name
}

func (p *Problem) failure() string {
	if words := keptWords[p.Limit]; words != "" {
		return words
	}
	return "let this job do something it shouldn't"
}

func Unfinished(inside, free error, calls int) error {
	switch {
	case inside != nil && free == nil && calls == 0:
		return fmt.Errorf("it did nothing inside peer's sandbox, but it worked without it: %w", inside)
	case inside != nil:
		return inside
	case free != nil:
		return fmt.Errorf("the same work without the sandbox: %w", free)
	}
	return nil
}

func (p *Problem) Retryable() bool { return p.Verdict != Fail }

func (p *Problem) Error() string {
	who := "the fence on this computer"
	if p.Seat != "" {
		who = p.program()
	}
	if p.Verdict == Fail {
		return fmt.Sprintf("peer did not start this job because, in a test just before it, %s %s (%s). Use another agent, or update peer", who, p.failure(), p.Why)
	}
	if p.Fix != "" {
		return fmt.Sprintf("peer did not start this job because it couldn't finish checking %s (%s). %s", who, p.Why, p.Fix)
	}
	return fmt.Sprintf("peer did not start this job because it couldn't finish checking %s (%s). Run it again, and use another agent if it keeps happening", who, p.Why)
}

func (p *Problem) RanOn(version string) string {
	if version == "" {
		version = "the last copy that passed"
	}
	if p.Verdict == Fail {
		return fmt.Sprintf("%s %s, so it ran on %s.", p.program(), p.failure(), version)
	}
	return fmt.Sprintf("peer couldn't check %s, so this ran on %s.", p.program(), version)
}

func (p *Problem) SignedOut(version, program string) string {
	return p.signedOut(runtime.GOOS, version, program)
}

func (p *Problem) signedOut(platform, version, program string) string {
	return fmt.Sprintf("peer kept %s %s to fall back on, but that copy isn't signed in. To use it, run %s in %s and sign in, then try again",
		SeatName(p.Seat), version, shelltext.Run(platform, program), shelltext.Terminal(platform))
}
