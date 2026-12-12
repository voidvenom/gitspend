//go:build linux

package license

import (
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxMachineIDBytes = 1024

func osMachineID() string {
	for _, p := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		if id := readSmallTextFile(p); id != "" {
			return id
		}
	}

	return ""
}

func readSmallTextFile(path string) string {
	clean := filepath.Clean(path)

	f, err := os.Open(clean)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(io.LimitReader(f, maxMachineIDBytes))
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(raw))
}
