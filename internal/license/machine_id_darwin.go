//go:build darwin

package license

import (
	"context"
	"os/exec"
	"time"
)

func osMachineID() string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
	if err != nil {
		return ""
	}

	return parseIOPlatformUUID(string(out))
}
