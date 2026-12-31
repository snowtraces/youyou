// Package cli holds the non-desktop modes of the single YOUYOU.exe binary:
// the headless agent runtime and offline SQLite maintenance commands.
package cli

import (
	"fmt"
	"strings"
)

type Mode string

const (
	ModeDesktop   Mode = "desktop"
	ModeAgent     Mode = "agent"
	ModeBackup    Mode = "backup"
	ModeRestore   Mode = "restore"
	ModeIntegrity Mode = "integrity"
	ModeHelp      Mode = "help"
	ModeVersion   Mode = "version"
)

type Command struct {
	Mode Mode
	Args []string
}

func Parse(args []string) (Command, error) {
	if len(args) == 0 {
		return Command{Mode: ModeDesktop}, nil
	}
	head := strings.ToLower(strings.TrimSpace(args[0]))
	switch head {
	case "", "desktop":
		if len(args) > 1 {
			return Command{}, fmt.Errorf("desktop 模式不接受额外参数: %q", args[1])
		}
		return Command{Mode: ModeDesktop}, nil
	case "agent":
		if len(args) == 2 && isHelp(args[1]) {
			return Command{Mode: ModeHelp}, nil
		}
		if len(args) > 1 {
			return Command{}, fmt.Errorf("agent 模式不接受额外参数: %q", args[1])
		}
		return Command{Mode: ModeAgent}, nil
	case "backup", "restore":
		return Command{Mode: Mode(head), Args: args[1:]}, nil
	case "integrity":
		return Command{Mode: ModeIntegrity, Args: args[1:]}, nil
	case "help", "--help", "-h":
		return Command{Mode: ModeHelp}, nil
	case "version", "--version", "-v":
		return Command{Mode: ModeVersion}, nil
	default:
		return Command{}, fmt.Errorf("未知子命令 %q", args[0])
	}
}

func isHelp(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "help", "--help", "-h":
		return true
	default:
		return false
	}
}

func Usage(exe string) string {
	exe = strings.TrimSpace(exe)
	if exe == "" {
		exe = "YOUYOU.exe"
	}
	return fmt.Sprintf(`呦呦 YOUYOU — 桌面应用、Agent Runtime 与数据工具（单可执行文件多模式）

用法：
  %s                         启动 Wails 3 桌面应用（默认）
  %s desktop                 同上，显式桌面模式
  %s agent                   无窗口运行 Agent Runtime + 认证 HTTP/WebSocket Gateway
  %s backup <目标.db>        创建 SQLite 一致性备份
  %s restore <备份.db>       恢复数据库（必须先关闭桌面与 agent 模式）
  %s integrity               检查当前 SQLite 数据库完整性
  %s help | --help           显示本帮助
  %s version | --version     显示版本

环境变量：
  YOUYOU_DATA_DIR            数据目录（默认 %%APPDATA%%\YOUYOU）
  YOUYOU_WORKSPACE           工作区根目录（默认 ~/.youyou/workspace）
  YOUYOU_AGENT_ADDR          agent 监听地址（默认 127.0.0.1:8787）
  YOUYOU_AGENT_TOKEN         agent Bearer 令牌（否则使用/生成 <dataDir>\agent.token）
  YOUYOU_SMOKE_MS            桌面冒烟计时自动退出（仅开发/自动化）
  YOUYOU_DEBUG_PORT          桌面 WebView2 CDP 调试端口（仅开发）
`, exe, exe, exe, exe, exe, exe, exe, exe)
}
