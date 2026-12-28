//go:build !linux

package hidden

import "os"

// PrivateHomes is the folder for the temporary homes of seats.
func PrivateHomes() (string, error) { return os.TempDir(), nil }
