// Re-export generated data contracts so UI code has one typed import point.
export * from "../../bindings/github.com/snowtraces/youyou/pkg/types/models.js";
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

/** Computer Use target app metadata for one-time task-scoped grants. */
export interface CUATarget {
  process_name: string;
  process_path?: string;
  pid?: number;
  window_title?: string;
  window_class?: string;
  hwnd?: number;
}

/** Active task-scoped Computer Use app authorization. */
export interface CUAGrant {
  scope: string;
  task_id: string;
  process_name: string;
  process_path?: string;
  window_title?: string;
  granted_at: string;
}

/** Runtime status snapshot returned by GetCUAStatus. */
export interface CUAStatus {
  enabled: boolean;
  emergency_stop: {
    active: boolean;
    reason?: string;
    updated_at?: string;
  };
  grants: CUAGrant[];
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
