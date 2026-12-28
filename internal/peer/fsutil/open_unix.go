//go:build !windows

package fsutil

import "os"

// OpenShared opens path read-only for a long-lived reader. On unix this is
// os.Open: an open reader never blocks a writer's rename or delete.
func OpenShared(path string) (*os.File, error) {
	return os.Open(path)
}
