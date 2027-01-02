# Capability Map: youyou-computer-use

> 状态：**已批准**（2027-01-02）
> 目标：增强 `youyou` 原生 Windows 桌面 Computer Use 能力，参考 OpenAI Codex 与 DeepSeek Harness (`dsh-computer-use`) 架构。

## 已确认的架构决策

1. **Windows 实现路线**：纯 Go + Win32 / COM 系统调用，保持单 `YOUYOU.exe` 零额外运行时依赖（不引入 Python/.NET Helper）。
2. **首期操作范式**：**Windows UI Automation（UIA）结构化控件优先 + 截图/坐标键鼠兜底**。
3. **授权模型**：引入 **App/窗口级一次性授权**（参考 DSH PTC 模式）——某任务内授权目标应用后，普通 UI 操作不再逐次弹窗；敏感窗口（密码框/UAC/凭据/系统设置等）与高危操作仍必须单独审批或拒绝。
4. **范围边界**：**浏览器自动化（Playwright/CDP）单独处理**，不包含在本倡议内。

## 模块表

| Module id | Responsibility | Depends on | Spec |
|---|---|---|---|
| `cua-policy` | 会话级 App/窗口一次性授权、L0–L4 风险判定、敏感窗口/输入拦截（密码框/凭据/高危快捷键）、`operation-submit` / `operation-prepare` 审计钩子与全局急停开关 | — | [SPEC-cua-policy.md](SPEC-cua-policy.md)（已批准） |
| `cua-vision` | 扩展 `internal/model` 消息结构以支持多模态图片输入（content parts / `image_url`）、图像缩放压缩与 token 预算控制（向后兼容现有纯文本调用） | — | [SPEC-cua-vision.md](SPEC-cua-vision.md)（已批准） |
| `cua-backend` | 纯 Go Windows 桌面原语：窗口枚举/定位、目标窗口/区域/全屏截图、DPI 缩放与坐标归一化、UIA 控件树读取与动作、键鼠输入（后台优先/前台兜底） | `cua-policy` | [SPEC-cua-backend.md](SPEC-cua-backend.md)（已批准） |
| `cua-tools` | 面向 `internal/tool.Registry` 的 `computer.*` 统一工具契约（Schema、风险分级、执行前 Preview 文本、结果元数据与非可信标记） | `cua-policy`, `cua-backend` | [SPEC-cua-tools.md](SPEC-cua-tools.md)（已批准） |
| `cua-runtime` | 规划器与任务引擎中的 CUA 闭环（观察→行动→UIA/视觉复核）、步数/频率/重试限制、失败回退与前端任务详情/授权 UI 展示 | `cua-vision`, `cua-tools` | [SPEC-cua-runtime.md](SPEC-cua-runtime.md)（已批准） |

## 构建顺序

```text
(cua-policy, cua-vision) → cua-backend → cua-tools → cua-runtime
```

- 依赖单向无环；跨模块契约定义在提供方模块的 Spec 中。
- 每个模块按 `Specify → Plan → Tasks → Implement` 独立门禁推进。
