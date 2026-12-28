package claude

import (
	"errors"
	"strings"

	"golang.org/x/sys/windows/registry"
)

func registryPolicies() (found []policyValue) {
	for _, name := range registryKeys {
		root, path, _ := strings.Cut(name, `\`)
		hive := registry.LOCAL_MACHINE
		if root == "HKCU" {
			hive = registry.CURRENT_USER
		}
		key, err := registry.OpenKey(hive, path, registry.QUERY_VALUE)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		value := policyValue{name: name}
		if err == nil {
			text, kind, readErr := key.GetStringValue("Settings")
			_ = key.Close()
			if errors.Is(readErr, registry.ErrNotExist) {
				continue
			}
			if readErr == nil && (kind == registry.SZ || !strings.Contains(text, "%")) {
				value.text = []byte(text)
			}
		}
		found = append(found, value)
	}
	return found
}
