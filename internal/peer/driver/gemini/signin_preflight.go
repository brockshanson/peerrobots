package gemini

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/authloc"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

var securityCommandContext = exec.CommandContext

func (d *Driver) PreflightSignIn(ctx context.Context, e *driver.Engagement) error {
	if d.cfg.SignInProbe != nil {
		return d.cfg.SignInProbe(ctx, e)
	}
	version := d.authLocationVersion()
	row, ok := authloc.FindForVersion(authloc.SeatGemini, tmpdirPlatform, version)
	if !ok || row.Evidence == authloc.Unmeasured {
		return unmeasuredSignInError(tmpdirPlatform, version)
	}
	_, addDir := d.resolveDirs(e)
	if err := d.checkWorkspace(addDir, e.OwnScratch); err != nil {
		return &driver.SignInError{Seat: d.Seat(), Code: driver.SignInFenceSetupFail, Message: err.Error()}
	}
	d.followUp, d.agentsLink = e.Turn > 1 || e.Continuation != nil, e.AgentsLink
	sh, err := d.prepareFence(addDir, e.CloseAlso...)
	if err != nil {
		return &driver.SignInError{Seat: d.Seat(), Code: driver.SignInFenceSetupFail, Message: "gemini sign-in preflight could not construct the scoped leg: " + err.Error()}
	}
	defer sh.Close()
	if missing := missingCredentialLocations(ctx, sh.Root, row, d.cfg.Environ, d.cfg.KeychainItemProbe); len(missing) == 0 {
		return nil
	} else {
		return missingSignInError(missing)
	}
}

// CredentialDescriptorPresent examines only offline credential metadata at a
// real home. Doctor uses it to remain read-only: it must not create a scoped
// HOME, stage a token, or start a provider process.
func CredentialDescriptorPresent(ctx context.Context, realHome, platform, version string) error {
	return CredentialDescriptorPresentWithKeychainProbe(ctx, realHome, platform, version, nil)
}

// CredentialDescriptorPresentWithKeychainProbe is CredentialDescriptorPresent
// with the metadata-only Keychain lookup injected. Tests use this seam so they
// never call /usr/bin/security or read a Keychain secret.
func CredentialDescriptorPresentWithKeychainProbe(ctx context.Context, realHome, platform, version string, keychainProbe func(context.Context, []string, string) error) error {
	row, ok := authloc.FindForVersion(authloc.SeatGemini, platform, version)
	if !ok || row.Evidence == authloc.Unmeasured {
		return unmeasuredSignInError(platform, version)
	}
	if missing := missingCredentialLocations(ctx, realHome, row, os.Environ, keychainProbe); len(missing) == 0 {
		return nil
	} else {
		return missingSignInError(missing)
	}
}

func unmeasuredSignInError(platform, version string) error {
	if version == "" {
		return &driver.SignInError{Seat: authloc.SeatGemini, Code: driver.SignInUnmeasured, Message: "could not determine agy version, so peer did not probe sign-in. Check that agy runs, or set PEER_AGY_BIN to agy " + agyPinFor(platform)}
	}
	return &driver.SignInError{Seat: authloc.SeatGemini, Code: driver.SignInUnmeasured, Message: "gemini sign-in descriptor is unmeasured for agy " + version + " on " + platform +
		", so peer will not stage your login for the agent and did not probe sign-in. Set PEER_AGY_BIN to agy " + agyPinFor(platform) +
		", the version this peer measured, or update peer once a release records agy " + version}
}

func credentialLocationsVisible(ctx context.Context, home, platform, version string, environ func() []string, keychainProbe func(context.Context, []string, string) error) bool {
	row, ok := authloc.FindForVersion(authloc.SeatGemini, platform, version)
	if !ok || row.Evidence == authloc.Unmeasured {
		return false
	}
	return len(missingCredentialLocations(ctx, home, row, environ, keychainProbe)) == 0
}

func credentialLocationsInRowVisible(ctx context.Context, home string, row authloc.Row, environ func() []string, keychainProbe func(context.Context, []string, string) error) bool {
	return len(missingCredentialLocations(ctx, home, row, environ, keychainProbe)) == 0
}

func missingCredentialLocations(ctx context.Context, home string, row authloc.Row, environ func() []string, keychainProbe func(context.Context, []string, string) error) []string {
	if environ == nil {
		environ = os.Environ
	}
	required := false
	requiredCredential := false
	requiredKeychain := false
	var missing []string
	for _, location := range row.Locations {
		if location.Required && location.Kind == authloc.Keychain {
			requiredKeychain = true
			break
		}
	}
	for _, location := range row.Locations {
		if !location.Required || location.Kind == authloc.Keychain {
			continue
		}
		required = true
		if location.Role == authloc.Credential {
			requiredCredential = true
		}
		if !locationVisible(ctx, home, location, environ, keychainProbe) {
			missing = append(missing, locationName(location))
		}
	}
	if len(missing) != 0 {
		if requiredKeychain {
			return append(missing, "(Keychain item not checked)")
		}
		return missing
	}
	for _, location := range row.Locations {
		if !location.Required || location.Kind != authloc.Keychain {
			continue
		}
		required = true
		if location.Role == authloc.Credential {
			requiredCredential = true
		}
		if !locationVisible(ctx, home, location, environ, keychainProbe) {
			missing = append(missing, locationName(location))
		}
	}
	if required {
		if !requiredCredential {
			return []string{"credential descriptor"}
		}
		return missing
	}

	for _, location := range row.Locations {
		if location.Role != authloc.Credential {
			continue
		}
		if locationVisible(ctx, home, location, environ, keychainProbe) {
			return nil
		}
	}
	return []string{"credential descriptor"}
}

func locationVisible(ctx context.Context, home string, location authloc.Location, environ func() []string, keychainProbe func(context.Context, []string, string) error) bool {
	switch location.Kind {
	case authloc.Keychain:
		return keychainItemExists(ctx, withHome(environ(), home), location.Path, keychainProbe)
	case authloc.File:
		info, err := os.Stat(filepath.Join(home, filepath.FromSlash(location.Path)))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
		return location.Role == authloc.State || info.Size() > 0
	default:
		return false
	}
}

func locationName(location authloc.Location) string {
	if location.Kind == authloc.Keychain {
		service, account := keychainItemAttributes(location.Path)
		if account != "" {
			return "Keychain item service " + service + ", account " + account
		}
		return "Keychain item service " + service
	}
	if location.Role == authloc.State {
		return "marker file " + location.Path
	}
	return "credential file " + location.Path
}

func missingSignInError(missing []string) error {
	if len(missing) == 1 && missing[0] == "credential descriptor" {
		return &driver.SignInError{Seat: authloc.SeatGemini, Code: driver.SignInNotSignedIn, Message: "gemini credentials are not visible; run `agy` once in a terminal to sign in, then retry"}
	}
	keychainNotChecked := false
	var descriptors []string
	for _, location := range missing {
		if location == "(Keychain item not checked)" {
			keychainNotChecked = true
			continue
		}
		descriptors = append(descriptors, location)
	}
	what := strings.Join(descriptors, " and ")
	message := "gemini sign-in evidence missing: " + what
	if keychainNotChecked {
		message += "; Keychain item not checked"
	}
	return &driver.SignInError{
		Seat:    authloc.SeatGemini,
		Code:    driver.SignInNotSignedIn,
		Message: message + "; run `agy` once in a terminal to sign in, then retry",
		Fix:     "missing " + what,
	}
}

func withHome(env []string, home string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		name, _, ok := strings.Cut(entry, "=")
		if ok && name == "HOME" {
			continue
		}
		out = append(out, entry)
	}
	return append(out, "HOME="+home)
}

func keychainItemExists(ctx context.Context, env []string, service string, probe func(context.Context, []string, string) error) bool {
	if probe == nil {
		probe = findGenericPasswordMetadata
		if tmpdirPlatform == "windows" {
			probe = findWindowsCredentialMetadata
		}
	}
	return probe(ctx, env, service) == nil
}

func findGenericPasswordMetadata(ctx context.Context, env []string, service string) error {
	service, account := keychainItemAttributes(service)
	args := []string{"find-generic-password", "-s", service}
	if account != "" {
		args = append(args, "-a", account)
	}
	cmd := securityCommandContext(ctx, "/usr/bin/security", args...)
	cmd.Env = env
	return cmd.Run()
}

func findWindowsCredentialMetadata(ctx context.Context, env []string, service string) error {
	service, account := keychainItemAttributes(service)
	target := service + ":" + account
	lookup := securityCommandContext(ctx, filepath.Join(os.Getenv("SystemRoot"), "System32", "cmdkey.exe"), "/list:"+target)
	lookup.Env = env
	out, err := lookup.Output()
	if err != nil {
		return err
	}
	if strings.Count(string(out), target) < 2 {
		return errors.New("no Windows credential named " + target)
	}
	return nil
}

func keychainItemAttributes(identifier string) (service, account string) {
	service, account, _ = strings.Cut(identifier, "/")
	return service, account
}
