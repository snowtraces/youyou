# 文档索引

项目入口与快速开始见根目录 [README](../README.md)。本目录保存产品、设计、协议和验证文档；
文档中的 `main` 指当前默认分支，历史实现细节以代码和 Git 历史为准。

## 开始之前

- [贡献指南](../CONTRIBUTING.md)：环境、构建、测试、提交与 PR 要求。
- [安全策略](../SECURITY.md)：漏洞报告渠道、安全模型和已知边界。
- [更新记录](../CHANGELOG.md)：版本变更与开发里程碑。
- [版本发布流程](release.md)：版本一致性、质量门禁、单文件发布构建与 GitHub Release 校验。
- [路线图](ROADMAP.md)：已落地能力与仍属规划的方向。

## 产品与设计

- [产品需求文档（PRD）](PRD.md)：目标用户、场景、功能范围与版本规划。文中同时包含长期愿景，
  当前实现状态以 [README](../README.md) 和路线图为准。
- [技术设计文档（TDD）](TDD.md)：模块划分、任务引擎、存储、安全与扩展设计。它是设计基线，
  部分早期方案（Browser、UI Automation、Android、Provider 路由等）尚未实现。
- [记忆主动沉淀策略（V1）](memory-consolidation-strategy.md)：默认自动、事后可管理的分层
  记忆树（事实叶 → 主题卡 → 作用域画像）、候选契约、自动写入与摘要重建、渐进披露召回与验收口径；
  V1 已实现。
- [架构决策记录（ADR）](ADR/README.md)：Wails 3 + React、持久化任务运行时、单可执行文件多模式。
- [API 与事件协议](API.md)：Wails 绑定、任务/审批、Gateway、MCP 与备份恢复。
- [原生桌面操控（Computer Use）规格](cua/CAPABILITY-MAP-cua.md)：能力地图及 5 个模块 Spec（`cua-policy`、`cua-vision`、`cua-backend`、`cua-tools`、`cua-runtime`）。
- [本地语音](voice.md)：`internal/voice` 的架构、资源校验、隐私边界和已知限制。

## 验证

- [验证记录](VALIDATION.md)：自动化检查命令、环境、覆盖范围与未覆盖项。

## 截图说明

- `frontend/screenshots/` 与 README 主图均为显式 `?mock=1` 的演示数据，不代表真实数据库或真实工具执行结果。
- 旧版 `docs/screenshots/` 真实桌面截图包含本机路径与私人参考项目文本，已从公开树移除。
- 提交新截图前请使用 Mock 数据或脱敏环境，并确认未出现 API Key、令牌、用户名、数据库路径和真实任务内容。
