//go:build !windows

package cli

// PrepareConsole is a no-op outside Windows.
func PrepareConsole() {}
