//go:build !linux

package setup

import "errors"

func defaultAppArmorLstat(string) (AppArmorPathInfo, error) {
	return AppArmorPathInfo{}, errors.New("AppArmor path ownership is available on Linux only")
}
