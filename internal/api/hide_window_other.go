//go:build !windows

package api

import "os/exec"

func hideScreenshotWindow(_ *exec.Cmd) {}
