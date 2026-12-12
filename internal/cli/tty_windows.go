//go:build windows

package cli

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

const winEnableEchoInput uint32 = 0x0004

var (
	kernel32DLL        = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode = kernel32DLL.NewProc("GetConsoleMode")
	procSetConsoleMode = kernel32DLL.NewProc("SetConsoleMode")
)

func isTerminalFile(f *os.File) bool {
	if f == nil {
		return false
	}

	var mode uint32
	return getConsoleMode(f.Fd(), &mode) == nil
}

func disableTerminalEcho(f *os.File) (func() error, error) {
	if f == nil {
		return nil, os.ErrInvalid
	}

	handle := f.Fd()

	var origMode uint32
	if err := getConsoleMode(handle, &origMode); err != nil {
		return nil, err
	}

	noEchoMode := origMode &^ winEnableEchoInput
	if err := setConsoleMode(handle, noEchoMode); err != nil {
		return nil, err
	}

	return func() error {
		err := setConsoleMode(handle, origMode)
		runtime.KeepAlive(f)
		return err
	}, nil
}

func getConsoleMode(handle uintptr, mode *uint32) error {
	//nolint:gosec // G103: passing *uint32 pointer directly to Win32 GetConsoleMode syscall.
	r1, _, callErr := procGetConsoleMode.Call(handle, uintptr(unsafe.Pointer(mode)))
	if r1 == 0 {
		return winCallError("GetConsoleMode", callErr)
	}

	return nil
}

func setConsoleMode(handle uintptr, mode uint32) error {
	r1, _, callErr := procSetConsoleMode.Call(handle, uintptr(mode))
	if r1 == 0 {
		return winCallError("SetConsoleMode", callErr)
	}

	return nil
}

func winCallError(op string, err error) error {
	if err == nil || errors.Is(err, syscall.Errno(0)) {
		return errors.New(op + " failed")
	}

	return err
}
