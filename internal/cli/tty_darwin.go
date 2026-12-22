//go:build darwin

package cli

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

func isTerminalFile(f *os.File) bool {
	if f == nil {
		return false
	}

	var termios syscall.Termios
	return ioctlTermios(f.Fd(), syscall.TIOCGETA, &termios) == 0
}

func disableTerminalEcho(f *os.File) (func() error, error) {
	if f == nil {
		return nil, os.ErrInvalid
	}

	fd := f.Fd()

	var orig syscall.Termios
	if errno := ioctlTermios(fd, syscall.TIOCGETA, &orig); errno != 0 {
		return nil, errno
	}

	updated := orig
	updated.Lflag &^= syscall.ECHO

	if errno := ioctlTermios(fd, syscall.TIOCSETA, &updated); errno != 0 {
		return nil, errno
	}

	return func() error {
		errno := ioctlTermios(fd, syscall.TIOCSETA, &orig)
		runtime.KeepAlive(f)
		if errno != 0 {
			return errno
		}

		return nil
	}, nil
}

func ioctlTermios(fd, req uintptr, t *syscall.Termios) syscall.Errno {
	//nolint:gosec // G103: passing *syscall.Termios pointer directly to macOS termios ioctl syscall.
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(unsafe.Pointer(t)))
	return errno
}
