package bead

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/standin"
)

// ActorEnv names the launcher-supplied tracker actor when --actor is absent.
const ActorEnv = "PEER_HIRE_ACTOR"

// ActorRequiredCode and ActorIsOperatorCode are the refusal codes a caller
// surfaces; neither is ever retried with a default.
const (
	ActorRequiredCode   = "hire_actor_required"
	ActorIsOperatorCode = "hire_actor_is_operator"
)

// ActorError is a refusal: hire writes to the tracker under an identity the
// launcher named, never one the tracker CLI falls back to.
type ActorError struct{ Code, Detail string }

func (e *ActorError) Error() string { return e.Code + ": " + e.Detail }

// ResolveActor returns the tracker actor for a hire. flag wins over
// PEER_HIRE_ACTOR. A bare name equal to an identity bd would fall back to
// (BD_ACTOR, git user.name, USER, LOGNAME) is refused, because then the
// record cannot tell the operator's own writes from the hire's; a qualified
// name ("you/peer-hire") is accepted.
func ResolveActor(flag string, getenv func(string) string, gitUserName func() string) (string, error) {
	actor := strings.TrimSpace(flag)
	if actor == "" {
		actor = strings.TrimSpace(getenv(ActorEnv))
	}
	if actor == "" {
		return "", &ActorError{ActorRequiredCode, "this hire writes to the issue tracker; pass --actor <name> or set " + ActorEnv}
	}
	if len(actor) > 128 || strings.ContainsFunc(actor, func(r rune) bool { return r <= ' ' || r == 0x7f }) || strings.HasPrefix(actor, "-") {
		return "", &ActorError{ActorRequiredCode, fmt.Sprintf("actor %q must be 1-128 printable characters with no spaces, not starting with '-'", actor)}
	}
	if strings.ContainsAny(actor, "/:@") {
		return actor, nil
	}
	owners := []string{getenv("BD_ACTOR"), getenv("USER"), getenv("LOGNAME")}
	if gitUserName != nil {
		owners = append(owners, gitUserName())
	}
	for _, o := range owners {
		if o = strings.TrimSpace(o); o != "" && strings.EqualFold(o, actor) {
			return "", &ActorError{ActorIsOperatorCode, fmt.Sprintf("actor %q is the operator's own tracker identity; qualify it, e.g. %s/peer-hire", actor, actor)}
		}
	}
	return actor, nil
}

// GitUserName is git's configured user.name for the cwd, or "" when unset.
func GitUserName() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := standin.Git(ctx, "config", "user.name").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
