package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type ambiguousDelegationError struct {
	DelegationID  string
	EngagementIDs []string
}

func (e *ambiguousDelegationError) Error() string {
	return fmt.Sprintf("%s matches %d engagements; use one full id: %s",
		e.DelegationID, len(e.EngagementIDs), strings.Join(e.EngagementIDs, ", "))
}

var shortEngagementID = regexp.MustCompile(`^[0-9a-hjkmnp-tv-z]{6}$`)

func resolveDelegationID(registryRoot, id string) (string, error) {
	find := registry.FindByDelegationID
	switch {
	case strings.HasPrefix(id, "dlg_"):
	case shortEngagementID.MatchString(id):
		find = registry.FindByShortID
	default:
		return id, nil
	}
	matches, err := find(registryRoot, id)
	if err != nil {
		return "", err
	}
	switch len(matches) {
	case 0:
		return id, nil
	case 1:
		return matches[0], nil
	default:
		return "", &ambiguousDelegationError{DelegationID: id, EngagementIDs: matches}
	}
}

func resolveCLIDelegationID(stdout, stderr *os.File, verb, registryRoot, id string, jsonOut bool) (resolved string, exitCode int, ok bool) {
	resolved, err := resolveDelegationID(registryRoot, id)
	if err == nil {
		return resolved, exitOK, true
	}
	var amb *ambiguousDelegationError
	if errors.As(err, &amb) {
		message := reportCLIError(stderr, verb, "ambiguous id", err)
		if jsonOut {
			writeAskCLIError(stdout, "ambiguous_delegation", message, id)
		}
		return "", exitRefused, false
	}
	reportIDCLIError(stdout, stderr, verb, "could not resolve id", id, err, jsonOut)
	return "", exitTransactionError, false
}
