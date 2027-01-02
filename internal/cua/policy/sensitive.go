package policy

import (
	"strings"

	"github.com/snowtraces/youyou/pkg/types"
)

var sensitiveProcessNames = map[string]bool{
	"keepass.exe":                  true,
	"keepassxc.exe":                true,
	"1password.exe":                true,
	"bitwarden.exe":                true,
	"lastpass.exe":                 true,
	"enpass.exe":                   true,
	"credentialuibroker.exe":       true,
	"consent.exe":                  true,
	"logonui.exe":                  true,
	"lockapp.exe":                  true,
	"taskmgr.exe":                  true,
	"regedit.exe":                  true,
	"mmc.exe":                      true,
	"secpol.msc":                   true,
	"sechealthui.exe":              true,
	"windowssecurity.exe":          true,
	"lsass.exe":                    true,
	"winlogon.exe":                 true,
	"systemsettingsadminflows.exe": true,
}

var sensitiveWindowTitleFragments = []string{
	"windows security",
	"windows 安全中心",
	"user account control",
	"用户帐户控制",
	"credential",
	"凭据",
	"password manager",
	"密码管理",
	"1password",
	"keepass",
	"bitwarden",
}

func checkSensitiveTarget(op Operation) (rule, reason string, blocked bool) {
	t := op.Target
	if t.IsSecureDesk {
		return "cua.deny.secure_desk", "拒绝访问安全桌面/锁屏/UAC 界面", true
	}
	if op.Kind.IsWrite() && t.IsElevated {
		return "cua.deny.elevated_window", "拒绝向管理员提权窗口派发键鼠或 UI 写操作", true
	}
	if op.Kind.IsWrite() && t.IsPassword {
		return "cua.deny.password_field", "拒绝向密码输入框写入或粘贴内容", true
	}

	proc := strings.ToLower(strings.TrimSpace(t.ProcessName))
	if sensitiveProcessNames[proc] {
		return "cua.deny.sensitive_process", "目标进程属于凭据、密码或系统安全类受保护进程", true
	}

	title := strings.ToLower(strings.TrimSpace(t.WindowTitle))
	for _, frag := range sensitiveWindowTitleFragments {
		if title != "" && strings.Contains(title, frag) {
			return "cua.deny.sensitive_window", "目标窗口属于凭据或系统安全敏感界面", true
		}
	}

	// Password control type check as defense in depth when IsPassword flag wasn't set.
	if op.Kind.IsWrite() && strings.Contains(strings.ToLower(t.ControlType), "password") {
		return "cua.deny.password_field", "拒绝向密码控件派发写操作", true
	}
	return "", "", false
}

func classifyKeyCombo(keys []string) (action Action, risk types.RiskLevel, rule, reason string, matched bool) {
	if len(keys) == 0 {
		return "", 0, "", "", false
	}
	normalized := make([]string, 0, len(keys))
	has := map[string]bool{}
	for _, k := range keys {
		token := normalizeKeyToken(k)
		if token == "" {
			continue
		}
		if !has[token] {
			has[token] = true
			normalized = append(normalized, token)
		}
	}
	if len(normalized) == 0 {
		return "", 0, "", "", false
	}

	// Hard deny OS-critical combos.
	if has["ctrl"] && has["alt"] && (has["delete"] || has["del"]) {
		return ActionDeny, types.RiskL4, "cua.deny.key.cad", "禁止发送 Ctrl+Alt+Delete 系统安全快捷键", true
	}
	if has["win"] && has["l"] {
		return ActionDeny, types.RiskL4, "cua.deny.key.lock", "禁止发送 Win+L 锁屏快捷键", true
	}
	if has["win"] && has["u"] {
		return ActionDeny, types.RiskL4, "cua.deny.key.security", "禁止发送系统安全/辅助功能快捷键", true
	}

	// L4 per-action approval for system shell/window-closing combos.
	if has["win"] && (has["r"] || has["x"] || has["e"]) {
		return ActionRequireApproval, types.RiskL4, "cua.approve.key.system", "系统启动/菜单快捷键属于高风险操作，需逐次审批", true
	}
	if has["alt"] && has["f4"] {
		return ActionRequireApproval, types.RiskL4, "cua.approve.key.close_window", "Alt+F4 可能关闭未保存窗口，需逐次审批", true
	}
	if has["ctrl"] && has["shift"] && has["esc"] {
		return ActionRequireApproval, types.RiskL4, "cua.approve.key.taskmgr", "打开任务管理器需逐次审批", true
	}

	return "", 0, "", "", false
}

func normalizeKeyToken(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "control", "lctrl", "rctrl":
		return "ctrl"
	case "menu", "lalt", "ralt":
		return "alt"
	case "lshift", "rshift":
		return "shift"
	case "meta", "super", "lwin", "rwin", "windows", "cmd":
		return "win"
	case "escape":
		return "esc"
	case "del":
		return "delete"
	case "enter":
		return "return"
	default:
		return s
	}
}
