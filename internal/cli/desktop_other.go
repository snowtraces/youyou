//go:build !windows

package cli

func PrepareDesktopLaunch() (childStarted bool, err error) { return false, nil }
