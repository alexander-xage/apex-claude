//go:build !windows

package sandbox

// AttachJobObject is a no-op on non-Windows platforms.
func AttachJobObject(pid int) (func() error, error) {
	return func() error { return nil }, nil
}
