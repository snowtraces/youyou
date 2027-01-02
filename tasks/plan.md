# Implementation Plan: 提示词审查与重构专项（prompt-audit）

基于已审批规格 [spec-prompt-audit.md](file:///c:/Users/cheng/code/youyou/docs/architecture/prompt-audit/spec-prompt-audit.md)。

## 组件与依赖顺序

1. **规划器公共规则与阶段提示词重构（`internal/agent/planner/prompts.go` + `planner.go` + `vision.go`）**
   - 先抽取 `untrustedDataRule`、`workspacePathRule`、`deliverableQualityRule`、`externalDelegateRule`、`timeoutHintRule` 作为单一事实源。
   - 重写 `planPrompt`、`repairPrompt`、`reconcilePrompt`、`continuePrompt`、`finalizePrompt`（保留 `identityPrompt` 原样），消除 C1–C4 冲突与 E1–E6 非通用示例，采用清晰 Markdown 分节与互斥输出模式说明。
   - 在 `planner.go` 去除 `system` 与 `user` 的动态状态重复双写（C6），理顺 `ForceDeliverable` 措辞（C4）。
2. **记忆模块提示词集中化与去冲突（`internal/memory/prompts.go` + `consolidator.go` + `summary.go`）**
   - 新增 `internal/memory/prompts.go`，抽取 `memoryExtractPrompt`、`memoryRelationPrompt`、`memorySummaryPrompt`。
   - 清理 `extract` 中会诱导浪费名额的 `assistant_inference` 输出枚举说明（C5），保持与 `validateRaw` 一致。
   - 可与组件 3 并行实施。
3. **工具描述泛化与一致性修复（`internal/tool/websearch/*`、`records/records.go`、`shell/shell.go`）**
   - 修复 T1（去除 `教育考试院`）、T2（`web.fetch` 兼容用户直传 URL）、T3（去除 `for a briefing`）、T4（补充 `timeout_ms` 参数描述）。
4. **测试精简与验证（`internal/agent/planner/planner_test.go` + 全模块验证）**
   - 将 `planner_test.go` 脆弱的旧文案子串断言精简为：关键契约断言 + 反向去冲突/去特化断言 + 动态状态不重复双写断言。
   - 执行 `go test` 与 `go vet`。

## 风险与缓解

- **JSON 字段契约漂移风险**：重构前对照 `modelPlanResponse`、`FailureReconcileOutcome`、`continue`、`rawExtraction`、`rawRelations`、`summaryOutput` 逐字段核对，确保零改名。
- **测试误改风险**：仅调整断言旧措辞的测试，不删除业务行为测试。
- **范围蔓延风险**：严格限定于规格中确认的 C1–C6、E1–E6、S1–S4、T1–T4，不动任何工具执行代码或流式提取器。

## 验证检查点

- Check 1：规划器与工具描述改动后 `go test ./internal/agent/planner/... ./internal/tool/...` 通过。
- Check 2：记忆模块改动后 `go test ./internal/memory/...` 通过。
- Check 3：最终 `go vet ./internal/agent/planner/... ./internal/memory/... ./internal/tool/...` 零问题。
