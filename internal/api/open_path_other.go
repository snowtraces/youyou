//go:build !windows

package api

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
)

func openPlatformPath(path string, reveal bool) error {
	var command *exec.Cmd
	if runtime.GOOS == "darwin" {
		args := []string{path}
		if reveal {
			args = []string{"-R", path}
		}
		command = exec.Command("open", args...)
	} else {
		target := path
		if reveal {
			target = filepath.Dir(path)
		}
		command = exec.Command("xdg-open", target)
	}
	if err := command.Start(); err != nil {
		return fmt.Errorf("启动桌面文件操作失败: %w", err)
	}
	go func() {
		_ = command.Wait()
	}()
	return nil
}
