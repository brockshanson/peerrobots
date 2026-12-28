package sitepipe

import (
	"context"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func fetchRevocation(ctx context.Context, host, address string) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(system, "curl.exe"), headRequest(host, address)...)
	cmd.Env = []string{"SystemRoot=" + filepath.Dir(system)}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
}
