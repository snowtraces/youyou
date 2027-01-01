//go:build windows

package api

import (
	"fmt"
	"syscall"

	"golang.org/x/sys/windows"
)

func openPlatformPath(path string, reveal bool) error {
	if reveal {
		verb, err := syscall.UTF16PtrFromString("open")
		if err != nil {
			return fmt.Errorf("打开文件夹失败: %w", err)
		}
		exe, err := syscall.UTF16PtrFromString("explorer.exe")
		if err != nil {
			return fmt.Errorf("打开文件夹失败: %w", err)
		}
		params, err := syscall.UTF16PtrFromString(`/select,"` + path + `"`)
		if err != nil {
			return fmt.Errorf("打开文件夹失败: %w", err)
		}
		if err := windows.ShellExecute(0, verb, exe, params, nil, windows.SW_SHOWNORMAL); err != nil {
			return fmt.Errorf("在文件夹中查看失败: %w", err)
		}
		return nil
	}
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return fmt.Errorf("打开文件失败: %w", err)
	}
	target, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return fmt.Errorf("打开文件失败: %w", err)
	}
	if err := windows.ShellExecute(0, verb, target, nil, nil, windows.SW_SHOWNORMAL); err != nil {
		return fmt.Errorf("启动默认应用打开文件失败: %w", err)
	}
	return nil
}
