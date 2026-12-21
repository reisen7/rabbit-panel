//go:build !linux

package update

// Binary apply is rejected on non-Linux hosts by ensureSystemctlAvailable.
func lockUpdateFile(string) (func(), error) { return func() {}, nil }
