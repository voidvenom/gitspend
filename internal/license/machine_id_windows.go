//go:build windows

package license

import (
	"strings"
	"syscall"
)

const windowsKeyWOW6464Key = 0x0100

func osMachineID() string {
	subkey, err := syscall.UTF16PtrFromString(`SOFTWARE\Microsoft\Cryptography`)
	if err != nil {
		return ""
	}

	var key syscall.Handle
	if err := syscall.RegOpenKeyEx(
		syscall.HKEY_LOCAL_MACHINE,
		subkey,
		0,
		syscall.KEY_READ|windowsKeyWOW6464Key,
		&key,
	); err != nil {
		return ""
	}
	defer func() {
		_ = syscall.RegCloseKey(key)
	}()

	valName, err := syscall.UTF16PtrFromString("MachineGuid")
	if err != nil {
		return ""
	}

	var (
		rawBuf  [512]byte
		valType uint32
		bufLen  = uint32(len(rawBuf))
	)

	if err := syscall.RegQueryValueEx(key, valName, nil, &valType, &rawBuf[0], &bufLen); err != nil {
		return ""
	}

	if valType != syscall.REG_SZ || bufLen < 2 || int(bufLen) > len(rawBuf) {
		return ""
	}

	n := int(bufLen) / 2
	u16 := make([]uint16, n)
	for i := range n {
		u16[i] = uint16(rawBuf[2*i]) | uint16(rawBuf[2*i+1])<<8
	}

	return strings.TrimSpace(syscall.UTF16ToString(u16))
}
