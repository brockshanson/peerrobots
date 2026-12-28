package selfcheck

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var errThisSystem = errors.New("peer cannot run the quick check on Windows yet")

func (s *System) measure() error {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	build, _, err := k.GetStringValue("CurrentBuildNumber")
	if err != nil {
		return err
	}
	patch, _, err := k.GetIntegerValue("UBR")
	if err != nil {
		return err
	}
	v := windows.RtlGetVersion()
	s.Build, s.CPU = fmt.Sprintf("%s.%d", build, patch), runtime.GOARCH
	s.Kernel = fmt.Sprintf("%d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
	s.Settings["desktop"] = fmt.Sprint(Desktop())
	s.Settings["raised"] = fmt.Sprint(windows.GetCurrentProcessToken().IsElevated())
	return nil
}

func Desktop() bool {
	var session uint32
	return windows.ProcessIdToSessionId(uint32(os.Getpid()), &session) == nil && session != 0
}

func networkID() string { return "" }

func environmentOf(int) ([]byte, error) { return nil, errThisSystem }

func ownProcess() error { return errThisSystem }

func ownSocket() error { return errThisSystem }

func identity(fs.FileInfo) (string, error) { return "", errThisSystem }
