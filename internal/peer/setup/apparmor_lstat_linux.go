//go:build linux

package setup

import (
	"fmt"
	"os"
	"syscall"
)

func defaultAppArmorLstat(path string) (AppArmorPathInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return AppArmorPathInfo{}, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return AppArmorPathInfo{}, fmt.Errorf("stat result for %q has no Unix owner", path)
	}
	return AppArmorPathInfo{UID: stat.Uid, Mode: info.Mode()}, nil
}
