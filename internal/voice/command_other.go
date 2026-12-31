//go:build !windows

package voice

import "os/exec"

func configureCommand(*exec.Cmd) {}
