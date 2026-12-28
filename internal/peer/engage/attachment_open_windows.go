//go:build windows

package engage

import "os"

func openAttachment(root *os.Root, name string) (*os.File, error) { return root.Open(name) }
