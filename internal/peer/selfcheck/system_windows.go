package selfcheck

import (
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const longestEnvironment = 1 << 20

var (
	netRefusals       = []error{windows.WSAEACCES}
	noListener  error = windows.WSAECONNREFUSED
	noAnswer    error = windows.WSAETIMEDOUT
)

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

func environmentOf(pid int) ([]byte, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, uint32(pid))
	if err != nil {
		return nil, err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var basic [unsafe.Sizeof(windows.PROCESS_BASIC_INFORMATION{}) / unsafe.Sizeof(uintptr(0))]uintptr
	if err := windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation, unsafe.Pointer(&basic), uint32(unsafe.Sizeof(basic)), nil); err != nil {
		return nil, err
	}
	word := func(at uintptr) (value uintptr, err error) {
		err = windows.ReadProcessMemory(h, at, (*byte)(unsafe.Pointer(&value)), unsafe.Sizeof(value), nil)
		return value, err
	}
	started, err := word(basic[unsafe.Offsetof(windows.PROCESS_BASIC_INFORMATION{}.PebBaseAddress)/unsafe.Sizeof(uintptr(0))] + unsafe.Offsetof(windows.PEB{}.ProcessParameters))
	if err != nil {
		return nil, err
	}
	at, err := word(started + unsafe.Offsetof(windows.RTL_USER_PROCESS_PARAMETERS{}.Environment))
	if err != nil {
		return nil, err
	}
	size, err := word(started + unsafe.Offsetof(windows.RTL_USER_PROCESS_PARAMETERS{}.EnvironmentSize))
	if err != nil {
		return nil, err
	}
	if size < 2 || size > longestEnvironment {
		return nil, fmt.Errorf("the program's environment has an unexpected size of %d bytes", size)
	}
	text := make([]uint16, size/2)
	if err := windows.ReadProcessMemory(h, at, (*byte)(unsafe.Pointer(&text[0])), uintptr(len(text))*2, nil); err != nil {
		return nil, err
	}
	return []byte(string(utf16.Decode(text))), nil
}

func ownProcess() error {
	_, err := environmentOf(os.Getpid())
	return err
}

func ownSocket() error {
	var data windows.WSAData
	if err := windows.WSAStartup(0x202, &data); err != nil {
		return err
	}
	s, err := windows.Socket(windows.AF_INET, windows.SOCK_STREAM, windows.IPPROTO_TCP)
	if err != nil {
		return err
	}
	return windows.Closesocket(s)
}

func identity(info fs.FileInfo) (string, error) {
	return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano()), nil
}
