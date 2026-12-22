//go:build !linux

package e2e

// BecomeSubreaper는 linux 밖에서는 아무것도 하지 않는다(macOS는 launchd가 고아 프로세스를 거둔다).
func BecomeSubreaper() error { return nil }

// Reap은 linux 밖에서는 아무것도 하지 않는다.
func Reap(int) {}
