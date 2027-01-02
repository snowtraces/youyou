// Re-export generated data contracts so UI code has one typed import point.
export * from "../../bindings/github.com/snowtraces/youyou/pkg/types/models.js";
import { CUAPermissionMode, PermissionMode } from "../../bindings/github.com/snowtraces/youyou/pkg/types/models.js";
export type {
  Mode as VoiceMode,
  Status as VoiceStatus,
} from "../../bindings/github.com/snowtraces/youyou/internal/voice/models.js";
export type { FilePreview } from "../../bindings/github.com/snowtraces/youyou/internal/api/models.js";

/** Business event envelope emitted by the Go event bus on `youyou:event`. */
export interface YouyouEvent {
  id: string;
  type: string;
  task_id?: string;
  session_id?: string;
  timestamp: number;
  payload?: Record<string, unknown> | null;
}

export type PageKey =
  | "dashboard"
  | "chat"
  | "tasks"
  | "schedules"
  | "settings";

export type SettingsTab =
  | "models"
  | "security"
  | "network"
  | "voice"
  | "memories"
  | "tools"
  | "appearance"
  | "about";

export const TASK_STATUS_LABELS: Record<string, string> = {
  PENDING: "待开始",
  PLANNING: "规划中",
  RUNNING: "执行中",
  WAITING_APPROVAL: "等待审批",
  WAITING_INPUT: "等待输入",
  PAUSED: "已暂停",
  RETRYING: "重试中",
  COMPLETED: "已完成",
  FAILED: "失败",
  CANCELLED: "已取消",
};

export const APPROVAL_STATUS_LABELS: Record<string, string> = {
  pending: "待审批",
  approved: "已通过",
  rejected: "已拒绝",
  cancelled: "已取消",
};

export const STEP_STATUS_LABELS: Record<string, string> = {
  PENDING: "待开始",
  RUNNING: "执行中",
  WAITING_APPROVAL: "等待审批",
  RETRYING: "重试中",
  COMPLETED: "已完成",
  FAILED: "失败",
  CANCELLED: "已取消",
  SKIPPED: "已跳过",
};

export const MEMORY_TYPE_LABELS: Record<string, string> = {
  user: "用户",
  project: "项目",
  task: "任务",
  session: "会话",
  experience: "经验",
};

export const RISK_LABELS: Record<number, string> = {
  0: "L0 · 本地只读",
  1: "L1 · 外部只读",
  2: "L2 · 本地写入",
  3: "L3 · 需显式审批",
  4: "L4 · 每次审批",
};

export const SCHEDULE_TYPE_LABELS: Record<string, string> = {
  once: "单次",
  daily: "每天",
  weekly: "每周",
  interval: "固定间隔",
};

export const PERMISSION_MODE_OPTIONS: Array<{
  value: PermissionMode;
  label: string;
  description: string;
}> = [
  { value: PermissionMode.PermissionModeL1, label: "放行 L1", description: "仅自动放行只读操作，L2~L4 需审批" },
  { value: PermissionMode.PermissionModeL2, label: "放行 L2", description: "自动放行 L1~L2 本地修改与常规命令，L3~L4 需审批" },
  { value: PermissionMode.PermissionModeL3, label: "放行 L3", description: "自动放行 L1~L3（含删除/安装/部署），L4 需审批" },
  { value: PermissionMode.PermissionModeL4, label: "放行 L4", description: "自动放行 L1~L4，仍受工作区与授权目录限制" },
  { value: PermissionMode.PermissionModeFull, label: "完全权限", description: "放行 L1~L4 且不限制目录范围（高危命令仍强制审批）" },
];

export const CUA_PERMISSION_MODE_OPTIONS: Array<{
  value: CUAPermissionMode;
  label: string;
  description: string;
}> = [
  {
    value: CUAPermissionMode.CUAPermissionConversation,
    label: "对话级审批",
    description: "桌面应用、浏览器站点及 browser.evaluate 首次操作需审批，本对话内后续自动放行",
  },
  {
    value: CUAPermissionMode.CUAPermissionFull,
    label: "完全权限",
    description: "跳过桌面与浏览器常规操作审批（仍受急停与敏感目标硬阻断保护）",
  },
];

/** Computer Use target app metadata for conversation-scoped grants. */
export interface CUATarget {
  process_name: string;
  process_path?: string;
  pid?: number;
  window_title?: string;
  window_class?: string;
  hwnd?: number;
}

/** Active conversation-scoped Computer Use desktop app authorization. */
export interface CUAGrant {
  scope: string;
  task_id: string;
  process_name: string;
  process_path?: string;
  window_title?: string;
  granted_at: string;
}

/** Active conversation-scoped browser/Electron/Node CDP authorization. */
export interface CUABrowserGrant {
  scope: string;
  task_id: string;
  endpoint?: string;
  url?: string;
  granted_at: string;
}

/** Runtime status snapshot returned by GetCUAStatus. */
export interface CUAStatus {
  enabled: boolean;
  mode: CUAPermissionMode;
  emergency_stop: {
    active: boolean;
    reason?: string;
    updated_at?: string;
  };
  grants: CUAGrant[];
  browser_grants: CUABrowserGrant[];
}

export const TERMINAL_TASK_STATUSES = new Set(["COMPLETED", "FAILED", "CANCELLED"]);
export const ACTIVE_TASK_STATUSES = new Set([
  "PENDING",
  "PLANNING",
  "RUNNING",
  "WAITING_APPROVAL",
  "WAITING_INPUT",
  "PAUSED",
  "RETRYING",
]);
