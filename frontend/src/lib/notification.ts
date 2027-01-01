import type { PageKey } from "../api/types";

export interface NotificationTargetInput {
  taskId?: string;
  taskSource?: string;
  taskType?: string;
  conversationId?: string;
}

export interface NotificationTarget {
  page: PageKey;
  params?: {
    conversationId?: string;
    taskId?: string;
  };
  label: string;
}

export function resolveNotificationTarget(input: NotificationTargetInput): NotificationTarget | null {
  const source = (input.taskSource ?? "").trim();
  const taskType = (input.taskType ?? "").trim();
  const conversationId = (input.conversationId ?? "").trim();
  const taskId = (input.taskId ?? "").trim();

  if (source.startsWith("schedule:") || taskType === "scheduled") {
    return {
      page: "schedules",
      label: "查看定时任务",
    };
  }
  const fromChat =
    source === "chat" || source === "conversation" || taskType === "chat" || taskType === "conversation";
  if (fromChat && conversationId) {
    return {
      page: "chat",
      params: { conversationId },
      label: "查看对话",
    };
  }
  if (taskId) {
    return {
      page: "tasks",
      params: { taskId },
      label: "查看任务",
    };
  }
  return null;
}
