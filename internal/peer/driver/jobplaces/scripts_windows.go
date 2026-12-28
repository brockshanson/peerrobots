package jobplaces

import (
	"strings"

	"golang.org/x/sys/windows/registry"
)

func runsOwnScripts() bool {
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		if policyIn(root, `SOFTWARE\Policies\Microsoft\Windows\PowerShell`) != "" {
			return false
		}
	}
	policy := policyIn(registry.CURRENT_USER, userPolicy)
	if policy == "" {
		policy = policyIn(registry.LOCAL_MACHINE, userPolicy)
	}
	switch strings.ToLower(policy) {
	case "remotesigned", "unrestricted", "bypass":
		return true
	}
	return false
}

const userPolicy = `SOFTWARE\Microsoft\PowerShell\1\ShellIds\Microsoft.PowerShell`

func policyIn(root registry.Key, path string) string {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	if _, _, err := k.GetIntegerValue("EnableScripts"); err == nil {
		return "set"
	}
	value, _, _ := k.GetStringValue("ExecutionPolicy")
	return value
}
