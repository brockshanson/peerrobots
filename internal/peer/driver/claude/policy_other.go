//go:build !windows

package claude

import (
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

const wslRegistryTool = "/mnt/c/Windows/System32/reg.exe"

func registryPolicies() []policyValue {
	if _, err := os.Stat(wslRegistryTool); err != nil {
		return nil
	}
	return askRegistry(func(key string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, wslRegistryTool, "query", key, "/v", "Settings").Output()
		return out, cmp.Or(ctx.Err(), err)
	})
}

func askRegistry(query func(key string) ([]byte, error)) (found []policyValue) {
	for _, key := range registryKeys {
		out, err := query(key)
		if errors.Is(err, context.DeadlineExceeded) {
			out = nil
		} else if err != nil {
			continue
		}
		found = append(found, policyValue{name: key, text: registryText(out)})
	}
	return found
}
