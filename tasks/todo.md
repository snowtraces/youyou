# Task List: 提示词审查与重构专项（prompt-audit）

- [x] Task 1: 重构规划器公共规则与阶段提示词，消除冲突与非通用示例（保留 `identityPrompt`）
  - Acceptance: 消除 C1–C4、E1–E6、S1/S2/S4；`prompts.go` 采用清晰分节与公共规则常量；`planner.go` 消除 C6 动态状态双写；`ForceDeliverable` 语义自洽。
  - Verify: `go vet ./internal/agent/planner/...`
  - Files: `internal/agent/planner/prompts.go`, `internal/agent/planner/planner.go`, `internal/agent/planner/vision.go`

- [x] Task 2: 抽取并规范化记忆模块提示词（消除 C5）
  - Acceptance: 新增 `internal/memory/prompts.go` 集中管理三条 system prompt；`consolidator.go` 与 `summary.go` 引用常量；`extract` 输出枚举不再诱导必丢弃的 `assistant_inference`；JSON 字段与 Go 结构体 100% 对齐。
  - Verify: `go test -v ./internal/memory/... && go vet ./internal/memory/...`
  - Files: `internal/memory/prompts.go`, `internal/memory/consolidator.go`, `internal/memory/summary.go`

- [x] Task 3: 修复工具描述 T1–T4（去特化、消冲突、补参数说明）
  - Acceptance: `search.go` 去除 `教育考试院`；`fetch.go` 兼容用户直传 URL；`records.go` 去除 `for a briefing`；`shell.go` 为 `timeout_ms` 补充说明。
  - Verify: `go test ./internal/tool/websearch/... ./internal/tool/records/... ./internal/tool/shell/...`
  - Files: `internal/tool/websearch/search.go`, `internal/tool/websearch/fetch.go`, `internal/tool/records/records.go`, `internal/tool/shell/shell.go`

- [x] Task 4: 精简 `planner_test.go` 提示词断言并完成全量回归验证
  - Acceptance: 旧脆弱子串断言精简为关键契约 + 反向去冲突/去特化/去双写断言；所有相关包 `go test` 与 `go vet` 全部通过。
  - Verify: `go test ./internal/agent/planner/... ./internal/memory/... ./internal/tool/websearch/... ./internal/tool/records/... ./internal/tool/shell/... && go vet ./internal/agent/planner/... ./internal/memory/... ./internal/tool/...`
  - Files: `internal/agent/planner/planner_test.go`
