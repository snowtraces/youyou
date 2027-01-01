import type { TaskEvent, TaskStep } from "../api/types";

export interface LiveActivity {
  id: string;
  stepId?: string;
  message: string;
  detail?: string;
  timestamp: number;
}

export const LIVE_EVENT_TYPES = new Set([
  "task.progress",
  "task.retrying",
  "task.repairing",
  "task.repaired",
  "task.continuing",
  "task.continued",
  "task.finalizing",
]);

export function eventToActivity(event: TaskEvent): LiveActivity | null {
  if (!LIVE_EVENT_TYPES.has(event.type)) return null;
  const payload = event.payload ?? {};
  const stepId = typeof payload.step_id === "string" && payload.step_id.trim() ? payload.step_id : undefined;
  const detail =
    typeof payload.detail === "string" && payload.detail.trim()
      ? payload.detail.trim()
      : typeof payload.error === "string" && payload.error.trim()
        ? payload.error.trim()
        : undefined;
  let message = typeof payload.message === "string" ? payload.message.trim() : "";
  if (!message) {
    if (event.type === "task.retrying") {
      const nextAttempt = typeof payload.next_attempt === "number" ? payload.next_attempt : undefined;
      message = nextAttempt ? `步骤失败，正在进行第 ${nextAttempt} 次重试` : "正在重试";
    } else if (event.type === "task.repairing") {
      message = "正在分析失败原因并修复执行计划";
    } else if (event.type === "task.repaired") {
      message = "执行计划已修复，准备继续执行";
    } else if (event.type === "task.continuing") {
      message = "正在根据结果规划下一步";
    } else if (event.type === "task.continued") {
      message = "已追加后续执行步骤";
    } else if (event.type === "task.finalizing") {
      message = "正在汇总执行结果并生成最终回复";
    }
  }
  if (!message) return null;
  return { id: event.id, stepId, message, detail, timestamp: event.created_at };
}

export function stepActivityEvents(events: TaskEvent[], stepId: string): LiveActivity[] {
  const list: LiveActivity[] = [];
  for (const event of events) {
    const item = eventToActivity(event);
    if (item && item.stepId === stepId) list.push(item);
  }
  return list;
}

export function latestLiveActivity(events: TaskEvent[]): LiveActivity | null {
  for (let i = events.length - 1; i >= 0; i--) {
    const item = eventToActivity(events[i]);
    if (item) return item;
  }
  return null;
}

export function resolveStepDurationMs(step: TaskStep, events: TaskEvent[], nowMs?: number): number | undefined {
  if (step.started_at && step.completed_at && step.completed_at >= step.started_at) {
    return step.completed_at - step.started_at;
  }
  for (let i = events.length - 1; i >= 0; i--) {
    const event = events[i];
    if (
      (event.type === "task.step.completed" || event.type === "task.step.failed") &&
      event.payload?.step_id === step.id
    ) {
      const ms = event.payload?.duration_ms;
      if (typeof ms === "number" && Number.isFinite(ms) && ms >= 0) {
        return ms;
      }
    }
  }
  if (nowMs && step.started_at && (step.status === "RUNNING" || step.status === "RETRYING") && nowMs >= step.started_at) {
    return nowMs - step.started_at;
  }
  return undefined;
}
