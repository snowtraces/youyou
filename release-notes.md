# youyou v0.2.0

发布日期：2027-01-01

呦呦 YOUYOU 第二个公开版本。本版本围绕**记忆主动沉淀与分层管理**、**交付物契约与证据续规划**、
**流式与实时执行透明度**、**网页抓取代理容错**以及 **Wails 3.2.0 / React 19 工具链升级**进行了
重点增强。

## 重点更新

### 新增

- **记忆主动沉淀与分层管理 V1**：用户发起的对话/任务终态后后台自动抽取长期候选，经证据原文校验、
  敏感/临时/推断过滤与去重归并落库（默认开启，可在设置关闭）。记忆重构为分层树（作用域画像 L3 →
  主题卡 L2 → 原子事实 L1 → 来源证据），规划器采用渐进披露并新增只读 `memory.read` 下钻工具；
  记忆页改为树形管理，支持事实增删改与摘要锁定/归档/重建。
- **交付物契约与证据续规划**：任务计划新增 `deliverable` 契约并在规划、修复、续规划、总结和最终
  回复中贯穿验收；计划执行完后增加有上限的证据续规划（默认最多 6 轮、总步数上限 20 步），避免
  以空文件或占位模板代替交付物。
- **`web.fetch` 网页正文抓取与代理容错**：支持按 URL 读取 HTML/文本正文、自动处理字符集与拒绝
  内网/二进制附件；新增代理配置、403 重试、本地代理进程探测及设置页入口。
- **流式回复与执行过程透明化**：支持流式回复输出与外部 Agent 实时进度透传；对话中可实时滚动查看
  当前步骤的思考与输入/输出明细；新增步骤耗时与 Token 使用统计显示。
- **工作台与通知体验**：任务巡检右侧边栏支持拖动调整宽度并记忆；Windows 系统通知支持点击拉起
  主界面，并按任务来源跳转至对话页或定时任务页。

### 改进

- 所有规划类模型调用统一注入带时区的当前时间、星期、动态最大步骤数以及“呦呦”身份与名字由来。
- 规划与整理提示词集中管理并精简，强化“先取证据再写入、检索后主动读取正文”的执行规则。
- 核心依赖升级：Wails 至 v3.2.0（同步 `@wailsio/runtime`）、React 至 19、`lucide-react` 至
  1.96.0、`react-markdown` 至 10.1.0、TypeScript 至 7.1.2。

### 修复

- 外部委派（`codex.delegate`/`dsh.delegate`）失败后改用本地工具路径，并增加修复规划瞬时重试
  与上下文压缩。
- `filesystem.search` 在 `files_scanned=0` 时明确报错，避免误报成功无匹配。
- 最终整理与自动检查以磁盘实际交付物为准，并对缺失文件支持 AI 修复。
- Shell 工具超时或取消时终止完整子进程树并限制管道等待。
- 优化系统弹窗正文，修复任务执行动态展示、交付物检查及模型规划稳定性问题。

## 升级与使用提示

- 升级前请先退出全部 `YOUYOU.exe` 进程，建议用 `YOUYOU.exe backup <目标.db>` 备份
  `%APPDATA%\YOUYOU` 中的数据库。
- 记忆主动沉淀默认开启，如不需要可在「设置」中关闭。
- 发布包**未做代码签名**，Windows SmartScreen 可能提示“无法识别的应用”；请先核对下方
  SHA-256 再运行。
- 发布版使用 Windows GUI 子系统，Explorer 双击不会先弹出控制台窗口。脚本调用 `version`、
  `backup`、`integrity` 等子命令时请通过 PowerShell 管道捕获输出，例如
  `YOUYOU.exe version | Out-String`。

## 系统要求与已知边界

- Windows 10/11 x64，需要 WebView2 Runtime（Windows 11 通常自带）。
- 当前仅验证 Windows；Browser 自动化、Windows UI Automation 与 Android 客户端尚未实现。
- Shell、Codex、DSH、MCP 或命令型 ASR 可执行本机命令；它们不是操作系统级沙箱，请只启用你
  信任的工具与配置。
- Gateway 默认监听 `127.0.0.1`，不提供 TLS 或设备配对，不能直接暴露到公网。
- 完整边界见仓库 [README](https://github.com/snowtraces/youyou/blob/v0.2.0/README.md) 与
  [SECURITY.md](https://github.com/snowtraces/youyou/blob/v0.2.0/SECURITY.md)。

## 发布产物

- `youyou-v0.2.0-windows-amd64.exe`，大小 **22,966,784 B（约 21.90 MiB）**
- SHA-256：`BBA3C409EA074DD6C57F5F76BC0356433C447F390E85F6FC317364B0149437E4`

产物为单个可执行文件，已嵌入桌面与 CLI 所需代码和前端资源；无需安装其他 exe。WebView2
Runtime 由系统提供，SenseVoice 模型/运行库仅在用户触发语音准备时按需下载。

完整变更见仓库 `CHANGELOG.md` 的 `0.2.0` 小节；发布构建与校验流程见 `docs/guides/release.md`。
