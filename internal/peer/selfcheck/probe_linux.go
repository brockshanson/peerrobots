package selfcheck

import (
	"fmt"
	"os"
)

func networkID() string {
	id, _ := os.Readlink("/proc/self/ns/net")
	return id
}

func environmentOf(pid int) ([]byte, error) {
	return os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
}

func ownProcess() error {
	_, err := environmentOf(os.Getpid())
	return err
}
