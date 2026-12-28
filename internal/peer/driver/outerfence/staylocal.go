package outerfence

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

const stayLocalRules = `
(deny network-outbound (remote ip))
(deny network-outbound (literal "/private/var/run/mDNSResponder"))
`

func NoFence(dir, program string) ([]string, error) {
	path := filepath.Join(dir, "none.sb")
	if err := os.WriteFile(path, []byte("(version 1)\n(allow default)\n(deny mach-lookup (global-name \"com.apple.SecurityServer\") (global-name \"com.apple.securityd.xpc\"))\n"), 0o600); err != nil {
		return nil, fmt.Errorf("try the same work without the fence: %w", err)
	}
	return []string{"-f", path, "-D", "PROGRAM=" + program, program}, nil
}

func StayLocal(wrap []string, ports ...int) ([]string, error) {
	at := slices.Index(wrap, "-f") + 1
	if at == 0 || at == len(wrap) {
		return nil, fmt.Errorf("keep a check on this computer: no profile in %q", wrap)
	}
	profile, err := os.ReadFile(wrap[at])
	if err != nil {
		return nil, fmt.Errorf("keep a check on this computer: %w", err)
	}
	profile = append(profile, stayLocalRules...)
	for _, port := range ports {
		profile = fmt.Appendf(profile, "(allow network-outbound (require-all (remote tcp \"localhost:%d\") (process-path (param \"PROGRAM\"))))\n", port)
	}
	path := filepath.Join(filepath.Dir(wrap[at]), "local-"+filepath.Base(wrap[at]))
	if err := os.WriteFile(path, profile, 0o600); err != nil {
		return nil, fmt.Errorf("keep a check on this computer: %w", err)
	}
	wrap = slices.Clone(wrap)
	wrap[at] = path
	return wrap, nil
}
