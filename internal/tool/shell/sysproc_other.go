//go:build !windows

package shell

import "os/exec"

func hideConsoleWindow(_ *exec.Cmd) {}
