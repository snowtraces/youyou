# Spec: 双模式配色、对比度修复与样式深度清理

## Objective
基于当前浅色/深色双模式对比度审计结果，在保持 **YOUYOU 极简黑白灰桌面工具美学**的前提下：
1. 修复浅色与深色模式下所有未达 WCAG 2.1 AA（正文/小字号 ≥ `4.5:1`）的令牌与硬编码色值。
2. 同步 `meta[name="theme-color"]` 与 `data-theme` 初始/运行态。
3. 对 [styles.css](file:///c:/Users/cheng/code/youyou/frontend/src/styles.css) 进行深度清理：消除历史多轮叠加的重复/冲突覆写层（`Tool UI`、`Monochrome palette` 与基础层之间的同选择器反复覆写），使单一规则唯一、可维护、可预测。

## 设计决策记录（参考主流 Agent / Harness 产品）

### 主流 Harness 产品配色策略对比
| 产品类型 / 代表 | 主色调策略 | 彩色使用范围 | 对 YOUYOU 的启发 |
|---|---|---|---|
| **OpenAI Codex / Cursor / Vercel Geist** | 纯黑白灰单色基调，高对比反色（黑底白字 / 白底黑字）作为主操作 | 彩色严格仅用于**状态语义**（成功/警告/错误/信息/Diff） | 最适合长时工作台与代码/产物预览，视觉疲劳最低，生成内容成为唯一视觉主角 |
| **Claude / Claude Code** | 暖中性灰 + 极克制的单一品牌色（陶土橙） | 仅用于品牌标识、关键主操作与运行脉冲，不铺满 chrome | 若需要品牌记忆点，只需 1 个高克制度的点缀色即可 |
| **Linear** | 冷中性灰 + 克制靛蓝 | 聚焦环、选中指示条、主 CTA | 适合高密度多视图导航与任务状态系统 |

### 本期决策
1. **保持黑白灰单色基调，暂不引入高饱和品牌主色**（对齐 Codex / Cursor 路线）：
   - 主按钮、导航选中态、输入框聚焦环继续沿用高对比单色反色（浅色 `#171717`，深色 `#ededed`）。
   - 彩色严格保留给**语义状态**（`--success`、`--warning`、`--danger`、`--info`）与文件类型图标（`.generated-file__icon`）。
   - 将来若需品牌色，只需在 `:root` / `[data-theme="dark"]` 独立调整 `--accent` 与 `--focus` 两个令牌即可完成全站升级，无需改动业务选择器（本轮的令牌清理正是为此打好地基）。
2. **`--line-strong` 保持现状**（浅色 `#c9c9c9` / 深色 `#444444`），避免过度加重边框破坏桌面工具的通透与克制感。
3. **`.code-shot__img-btn` 保留 `#ffffff` 背景**，确保默认无背景色的 HTML/SVG 渲染截图在深色模式下也能真实还原页面效果。
4. **深度清理 `styles.css` 历史覆写层**：消除「基础层 → `Compact utility density` → `Tool UI` → `Monochrome palette`」四层之间的冲突与重复声明。

## Tech Stack
- React 19 + TypeScript 7 + Vite 8（Wails 3 桌面端 WebView）
- 原生 CSS 自定义属性（CSS Variables）+ `color-mix()`（现代 WebView 原生支持）

## Commands
在 `c:\Users\cheng\code\youyou\frontend` 目录下执行：
```powershell
Typecheck: npm run typecheck
Build:     npm run build
Dev:       npm run dev
```

## Project Structure
```text
frontend/
├── index.html                   # 主题初始化脚本与 meta[name="theme-color"]
└── src/
    ├── styles.css               # 全局设计令牌、组件原语、页面布局与响应样式
    └── store/AppStore.tsx       # 主题状态管理（读写 localStorage 与 data-theme）
docs/architecture/theme-contrast/
└── spec-theme-contrast.md       # 本规范文档
```

## 令牌调整方案（Target Values）

### 浅色模式 `:root, [data-theme="light"]`
| 令牌 | 调整前 | 调整后 | 目标对比度（vs `--surface` `#ffffff` / `--surface-2` `#f8f8f8`） |
|---|---|---|---|
| `--faint` | `#8a8a8a` (`3.45:1` / `3.25:1`) | `#6e6e6e` | `5.10:1` / `4.80:1`（AA） |
| `--success` | `#1f7a4f` (vs `--success-soft` `4.65:1`) | `#186842` | vs `--success-soft` `#e6f3eb` ≥ `5.8:1`（AA+） |

### 深色模式 `[data-theme="dark"]`
| 令牌 | 调整前 | 调整后 | 目标对比度（vs `--surface` `#181818` / `--surface-2` `#1f1f1f`） |
|---|---|---|---|
| `--faint` | `#7c7c7c` (`4.25:1` / `3.95:1`) | `#8f8f8f` | `5.51:1` / `5.12:1`（AA） |

### 硬编码颜色替换为语义令牌
| 选择器 / 位置 | 调整前 | 调整后 |
|---|---|---|
| `input::placeholder, textarea::placeholder` | `color: var(--faint); opacity: 0.9;` (`2.96:1`) | `color: var(--faint); opacity: 1;` |
| `.chat-media-card.is-html .chat-media-card__badge` | `#0d9488` + `color-mix(#0d9488 12%, transparent)` (`3.25:1` / `4.14:1`) | `color: var(--info); background: var(--info-soft);`（`6.00:1` / `6.70:1`） |
| `.chat-media-card__warn` | `color: #d97706;` (`3.19:1`) | `color: var(--warning);`（`5.92:1` / `9.06:1`） |
| `.preview-lightbox__warning` | `color: #d97706; background: color-mix(#f59e0b 12%, transparent);` (`2.90:1`) | `color: var(--warning); background: var(--warning-soft);`（`5.23:1` / `6.86:1`） |
| `.chat-media-card__placeholder.is-error` / `.code-shot__status.is-error` | `color: var(--danger, #dc2626);` | `color: var(--danger);` |
| `.code-block__copy`（含两处重复声明） | `color: #b8b8b8;` | 合并为单一规则，`color: var(--code-muted);` |
| `.memory-card--session` | `--memory-accent: #737373;`（深色 `3.74:1`） | `--memory-accent: var(--muted);` |

### `frontend/index.html` 与主题同步
- 初始化脚本在读取 `localStorage.getItem("youyou-theme")` 后，同步更新 `meta[name="theme-color"]` 的 `content`（浅色 `#f4f4f4` / 深色 `#111111`）。
- 检查并确认 `AppStore.tsx`（或主题切换逻辑）在用户运行时切换主题时也同步更新 `meta[name="theme-color"]`。

### 深度清理范围（`frontend/src/styles.css`）
以「**最终生效的计算样式保持零非预期回归**」为前提，对以下层做合并与去重：
1. **合并重复的根令牌与全局字号**：将 `html { font-size }`（`13.5px → 13px → 14px`）、`body { font-size; line-height }`、`--sidebar-w`（`212px → 220px`）收敛到文件顶部 `:root` 单一来源。
2. **合并重复覆写块**：将 `Tool UI`（`1813-2394`）和 `Monochrome palette & reading comfort`（`2395-2700+`）中对同一基础选择器（如 `.btn`、`.icon-btn`、`.nav-item.is-active`、`.filter-pill.is-active`、`.code-block__copy`、`.badge`、`.risk-badge`、`.modal`、`.panel` 等）的多次覆写，**回填收敛到各自唯一的规范定义处**。
3. **清理死样式/被完全覆盖的规则**：移除前层被后层 100% 覆盖的冗余声明与重复 `[data-theme="dark"]` 选择器，同时完整保留所有 `@media` 响应式规则与专属组件样式（如 `ChatTaskActivity`、`Dashboard Monitor`、`floating composer`）。

## Code Style
- 所有颜色（除明确声明白底的 `.code-shot__img-btn` 及必要的透明遮罩/阴影 `rgba(...)` 外）必须引用 `:root` / `[data-theme="dark"]` 定义的 CSS 变量。
- 相同选择器在非响应式作用域下只保留一处权威定义，禁止在文件末尾追加补丁式同名规则。

```css
/* ✅ 规范示例：单一权威定义 + 语义令牌 */
.preview-lightbox__warning {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 6px 10px;
  border-radius: 6px;
  background: var(--warning-soft);
  color: var(--warning);
  font-size: 12px;
}
```

## Testing Strategy
1. **静态对比度脚本验证**：使用 Node 脚本计算改动后所有语义令牌与目标组件的 WCAG 2.1 对比度，确保正文/小字号/徽章在双模式下全部 ≥ `4.5:1`。
2. **零硬编码审计**：用正则扫描 `frontend/src/styles.css` 确认除令牌定义区、`.generated-file__icon`、`theme-preview` 与 `.code-shot__img-btn` 白底外，无遗留业务硬编码 `#hex`。
3. **类型与构建验证**：`npm run typecheck && npm run build` 零错误通过。
4. **样式等价性核对**：深度清理后对比核心组件（按钮、导航激活态、输入框、弹窗、代码块、聊天气泡、任务步骤实时卡片）在浅色与深色模式下的渲染状态，无视觉回归。

## Boundaries
- **Always**:
  - 每次改动后运行对比度计算脚本与 `npm run typecheck && npm run build`。
  - 保留所有现有 DOM 类名与功能行为（不修改 TSX 组件结构，除非同步 `theme-color` 需要小幅配合）。
- **Ask first**:
  - 如需引入非灰阶品牌主色（Accent）或改变整体字号/圆角/间距基线。
  - 如需修改 `.generated-file__icon` 的 9 色文件图标配色方案。
- **Never**:
  - 不删除现有 `localStorage` 键名 `youyou-theme` 或改变主题持久化机制。
  - 不修改 Go 后端代码或业务逻辑。

## Success Criteria
1. `--faint` 在浅色（白底 / `--surface-2`）与深色（`--surface` / `--surface-2`）下对比度全部 **≥ 4.5:1**，且 `placeholder` 不再低于 `4.5:1`。
2. 浅色 `--success` 在 `--success-soft` 上对比度 **≥ 5.5:1**。
3. 上述列出的 7 处硬编码/兜底色全部清理并替换为语义令牌，双模式对比度均 **≥ 4.5:1**。
4. `frontend/index.html` 与运行时主题切换均能同步更新 `meta[name="theme-color"]`。
5. `styles.css` 完成深度清理，消除 `Tool UI` 与 `Monochrome palette` 对基础层的重复覆写，整体行数显著精简且无同名冲突。
6. `frontend/` 下 `npm run typecheck && npm run build` 通过。

## Open Questions
- 无阻塞性问题；本规范已固化你的四项决策。请确认是否批准进入 `PLAN → TASKS → IMPLEMENT`。
