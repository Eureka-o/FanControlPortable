//go:build !windows

package powernotify

// IsOnBatteryPower reports false on non-Windows platforms.
func IsOnBatteryPower() bool {
	return false
}

// SetProcessEcoQoS is a no-op on non-Windows platforms.
func SetProcessEcoQoS(_ bool) bool {
	return false
}
