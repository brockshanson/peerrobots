package savedvars

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// System is this machine's registry.
var System = Registry{Access: access, List: list, Set: set, Remove: remove, Drop: drop, Changed: changed}

var sendMessageTimeout = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")

func access(key string) (string, bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, key, windows.READ_CONTROL)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer k.Close()
	sd, err := windows.GetSecurityInfo(windows.Handle(k), windows.SE_REGISTRY_KEY, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return "", false, err
	}
	return sd.String(), true, nil
}

func failed(key string, err error) error {
	return fmt.Errorf(`HKEY_CURRENT_USER\%s: %w`, key, err)
}

func list(key string) ([]Value, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, failed(key, err)
	}
	defer k.Close()
	names, err := k.ReadValueNames(0)
	if err != nil {
		return nil, failed(key, err)
	}
	values := make([]Value, 0, len(names))
	for _, name := range names {
		text, kind, err := k.GetStringValue(name)
		if err != nil {
			return nil, failed(key, fmt.Errorf("%s: %w", name, err))
		}
		values = append(values, Value{Name: name, Text: text, Expand: kind == registry.EXPAND_SZ})
	}
	return values, nil
}

func set(key string, v Value) error {
	var k registry.Key
	var err error
	if key == sessionKey {
		k, err = registry.OpenKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	} else {
		k, _, err = registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	}
	if err != nil {
		return failed(key, err)
	}
	defer k.Close()
	write := k.SetStringValue
	if v.Expand {
		write = k.SetExpandStringValue
	}
	if err := write(v.Name, v.Text); err != nil {
		return failed(key, err)
	}
	return nil
}

func remove(key, name string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	if err == nil {
		defer k.Close()
		err = k.DeleteValue(name)
	}
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return failed(key, err)
	}
	return nil
}

func drop(key string) error {
	if err := registry.DeleteKey(registry.CURRENT_USER, key); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return failed(key, err)
	}
	return nil
}

func changed() {
	const everyWindow, settingChange, skipHung = 0xffff, 0x1a, 2
	area, _ := windows.UTF16PtrFromString("Environment")
	var result uintptr
	sendMessageTimeout.Call(everyWindow, settingChange, 0, uintptr(unsafe.Pointer(area)), skipHung, 1000, uintptr(unsafe.Pointer(&result)))
}
