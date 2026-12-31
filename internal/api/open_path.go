package api

import (
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"
)

func OpenPath(path string, reveal bool) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		if reveal {
			command = exec.Command("explorer.exe", "/select,"+path)
		} else {
			command = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", fileURL(path))
		}
	case "darwin":
		args := []string{path}
		if reveal {
			args = []string{"-R", path}
		}
		command = exec.Command("open", args...)
	default:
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

func fileURL(path string) string {
	path = filepath.ToSlash(path)
	if len(path) >= 2 && path[1] == ':' {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}
