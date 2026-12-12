//go:build !linux && !darwin && !windows

package license

func osMachineID() string {
	return ""
}
