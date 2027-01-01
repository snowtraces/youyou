import type { LucideIcon } from "lucide-react";
import {
  AlertTriangle,
  CheckCircle2,
  Circle,
  CircleDot,
  Clock,
  LoaderCircle,
  PauseCircle,
  RefreshCw,
  XCircle,
} from "lucide-react";
import type { PageKey, TaskStatus } from "../api/types";

export type Tone = "neutral" | "accent" | "success" | "warning" | "danger" | "info";

export function cx(...parts: Array<string | false | null | undefined>): string {
  return parts.filter(Boolean).join(" ");
}

export function errorMessage(error: unknown): string {
  if (typeof error === "string") return error.replace(/^Error:\s*/i, "") || "操作失败，请稍后重试";
  if (error && typeof error === "object") {
    const candidate = error as { message?: unknown; cause?: unknown; data?: unknown };
    if (typeof candidate.message === "string" && candidate.message.trim()) {
      return candidate.message.replace(/^Error:\s*/i, "");
    }
    if (typeof candidate.data === "string" && candidate.data.trim()) return candidate.data;
  }
  return "操作失败，请稍后重试";
}

export function formatTime(timestamp?: number, fallback = "—"): string {
  if (!timestamp) return fallback;
  const date = new Date(timestamp);
  if (Number.isNaN(date.getTime())) return fallback;
  return new Intl.DateTimeFormat("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  }).format(date).replace(/\//g, "-");
}

export function formatClock(timestamp?: number, fallback = "—"): string {
  if (!timestamp) return fallback;
  const date = new Date(timestamp);
  if (Number.isNaN(date.getTime())) return fallback;
  return new Intl.DateTimeFormat("zh-CN", {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  }).format(date);
}

export function formatFullTime(timestamp?: number, fallback = "—"): string {
  if (!timestamp) return fallback;
  const date = new Date(timestamp);
  if (Number.isNaN(date.getTime())) return fallback;
  return new Intl.DateTimeFormat("zh-CN", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  }).format(date).replace(/\//g, "-");
}

export function formatIn(timestamp?: number): string {
  if (!timestamp) return "未安排";
  const diff = timestamp - Date.now();
  if (diff <= 0) return "即将开始";
  const minutes = Math.round(diff / 60000);
  if (minutes < 1) return "不到 1 分钟";
  if (minutes < 60) return `${minutes} 分钟后`;
  const hours = Math.round(minutes / 60);
  if (hours < 24) return `${hours} 小时后`;
  return `${Math.round(hours / 24)} 天后`;
}

export function formatAgo(timestamp?: number, fallback = "—"): string {
  if (!timestamp) return fallback;
  const diff = Date.now() - timestamp;
  if (diff < 0) return formatIn(timestamp);
  const minutes = Math.floor(diff / 60000);
  if (minutes < 1) return "刚刚";
  if (minutes < 60) return `${minutes} 分钟前`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours} 小时前`;
  const days = Math.floor(hours / 24);
  return `${days} 天前`;
}

export function formatBytes(bytes?: number): string {
  if (!bytes || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB"];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  return `${value.toFixed(unit === 0 ? 0 : 1)} ${units[unit]}`;
}

export function formatDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return "—";
  if (seconds < 60) return `${seconds} 秒`;
  const minutes = Math.floor(seconds / 60);
  const rest = seconds % 60;
  return rest ? `${minutes} 分 ${rest} 秒` : `${minutes} 分钟`;
}

export function formatDurationMs(ms?: number): string {
  if (ms === undefined || ms === null || !Number.isFinite(ms) || ms < 0) return "—";
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const seconds = ms / 1000;
  if (seconds < 60) return `${seconds < 10 ? seconds.toFixed(1) : Math.round(seconds)}s`;
  const totalSeconds = Math.round(seconds);
  const minutes = Math.floor(totalSeconds / 60);
  const rest = totalSeconds % 60;
  return rest ? `${minutes}m ${rest}s` : `${minutes}m`;
}

export function formatTokens(count?: number): string {
  if (count === undefined || count === null || !Number.isFinite(count) || count <= 0) return "0";
  if (count < 1000) return `${Math.round(count)}`;
  if (count < 100000) return `${(count / 1000).toFixed(1)}k`;
  if (count < 1000000) return `${Math.round(count / 1000)}k`;
  return `${(count / 1000000).toFixed(2)}M`;
}

export function formatTokenCount(count?: number): string {
  if (count === undefined || count === null || !Number.isFinite(count) || count <= 0) return "0";
  return Math.round(count).toLocaleString("zh-CN");
}

export function prettyJson(value: unknown): string {
  if (typeof value === "string") {
    try {
      return JSON.stringify(JSON.parse(value), null, 2);
    } catch {
      return value;
    }
  }
  if (value === undefined || value === null) return "—";
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return String(value);
  }
}

export function truncate(text: string, max = 76): string {
  const flat = text.replace(/\s+/g, " ").trim();
  const chars = Array.from(flat);
  return chars.length <= max ? flat : `${chars.slice(0, max).join("")}…`;
}

export function statusTone(status: string): Tone {
  switch (status) {
    case "COMPLETED":
    case "completed":
    case "approved":
      return "success";
    case "WAITING_APPROVAL":
    case "PAUSED":
    case "WAITING_INPUT":
    case "pending":
    case "running":
      return "warning";
    case "FAILED":
    case "failed":
    case "rejected":
      return "danger";
    case "CANCELLED":
    case "cancelled":
    case "SKIPPED":
    case "archived":
      return "neutral";
    default:
      return "info";
  }
}

export function statTone(ok: boolean): "is-ok" | "is-warn" {
  return ok ? "is-ok" : "is-warn";
}

export interface StatusMeta {
  label: string;
  tone: Tone;
  icon: LucideIcon;
  spin?: boolean;
}

export function taskStatusMeta(status: TaskStatus | string): StatusMeta {
  switch (status) {
    case "PENDING":
      return { label: "待开始", tone: "neutral", icon: Circle };
    case "PLANNING":
      return { label: "规划中", tone: "info", icon: LoaderCircle, spin: true };
    case "RUNNING":
      return { label: "执行中", tone: "success", icon: CircleDot };
    case "WAITING_APPROVAL":
      return { label: "等待审批", tone: "warning", icon: AlertTriangle };
    case "WAITING_INPUT":
      return { label: "等待输入", tone: "warning", icon: CircleDot };
    case "PAUSED":
      return { label: "已暂停", tone: "warning", icon: PauseCircle };
    case "RETRYING":
      return { label: "重试中", tone: "info", icon: RefreshCw };
    case "COMPLETED":
      return { label: "已完成", tone: "success", icon: CheckCircle2 };
    case "FAILED":
      return { label: "失败", tone: "danger", icon: XCircle };
    case "CANCELLED":
      return { label: "已取消", tone: "neutral", icon: XCircle };
    default:
      return { label: status || "未知", tone: "neutral", icon: Circle };
  }
}

export function stepStatusMeta(status: string): StatusMeta {
  switch (status) {
    case "PENDING":
      return { label: "待开始", tone: "neutral", icon: Circle };
    case "RUNNING":
      return { label: "执行中", tone: "success", icon: LoaderCircle, spin: true };
    case "WAITING_APPROVAL":
      return { label: "等待审批", tone: "warning", icon: Clock };
    case "RETRYING":
      return { label: "重试中", tone: "info", icon: RefreshCw };
    case "COMPLETED":
      return { label: "已完成", tone: "success", icon: CheckCircle2 };
    case "FAILED":
      return { label: "失败", tone: "danger", icon: XCircle };
    case "CANCELLED":
      return { label: "已取消", tone: "neutral", icon: XCircle };
    case "SKIPPED":
      return { label: "已跳过", tone: "neutral", icon: Circle };
    default:
      return { label: status || "未知", tone: "neutral", icon: Circle };
  }
}

export function scheduleTypeText(job: {
  schedule_type: string;
  time_of_day?: string;
  weekday?: number;
  interval_seconds?: number;
  run_at?: number;
}): string {
  switch (job.schedule_type) {
    case "once":
      return job.run_at ? `单次 · ${formatFullTime(job.run_at)}` : "单次";
    case "daily":
      return `每天 ${job.time_of_day || "09:00"}`;
    case "weekly":
      return `每周${["日", "一", "二", "三", "四", "五", "六"][job.weekday ?? 0]} ${job.time_of_day || "09:00"}`;
    case "interval":
      return `每 ${formatInterval(job.interval_seconds || 0)}`;
    default:
      return job.schedule_type;
  }
}

export function formatInterval(seconds: number): string {
  if (seconds > 0 && seconds % 86400 === 0) return `${seconds / 86400} 天`;
  if (seconds > 0 && seconds % 3600 === 0) return `${seconds / 3600} 小时`;
  if (seconds > 0 && seconds % 60 === 0) return `${seconds / 60} 分钟`;
  return `${seconds} 秒`;
}

export function pageMeta(page: PageKey): { title: string } {
  switch (page) {
    case "dashboard":
      return { title: "工作台" };
    case "chat":
      return { title: "对话" };
    case "tasks":
      return { title: "任务" };
    case "schedules":
      return { title: "定时任务" };
    case "memories":
      return { title: "记忆" };
    case "tools":
      return { title: "工具" };
    case "settings":
      return { title: "设置" };
    default:
      return { title: "呦呦" };
  }
}

/** Clipboard helper that also works in older embedded WebViews. */
export async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Fall through to the textarea approach.
  }
  try {
    const area = document.createElement("textarea");
    area.value = text;
    area.style.position = "fixed";
    area.style.opacity = "0";
    document.body.appendChild(area);
    area.select();
    const ok = document.execCommand("copy");
    area.remove();
    return ok;
  } catch {
    return false;
  }
}
