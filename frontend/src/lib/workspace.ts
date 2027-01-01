import type { Conversation } from "../api/types";

export const DEFAULT_WORKSPACE_KEY = "__default__";
export const MAX_CONVERSATIONS_PER_WORKSPACE = 3;
export const CONVERSATIONS_PAGE_STEP = 10;
export const DEFAULT_EXPANDED_WORKSPACES = 5;
export const WORKSPACES_PAGE_STEP = 10;

export interface WorkspaceConversationGroup {
  key: string;
  name: string;
  path: string;
  isDefault: boolean;
  totalCount: number;
  latestUpdatedAt: number;
  conversations: Conversation[];
}

export function normalizeWorkspacePath(path: string): string {
  return path.trim().replace(/[\\/]+$/, "").toLowerCase();
}

export function workspaceDisplayName(path: string): string {
  const segments = path.trim().replace(/[\\/]+$/, "").split(/[\\/]/);
  return segments[segments.length - 1] || "工作区";
}

export function groupConversationsByWorkspace(
  conversations: Conversation[],
  limitPerGroup?: number,
): WorkspaceConversationGroup[] {
  const map = new Map<string, Omit<WorkspaceConversationGroup, "conversations"> & { all: Conversation[] }>();

  for (const conversation of conversations) {
    const isDefault = conversation.workspace_is_default || !conversation.workspace?.trim();
    const key = isDefault ? DEFAULT_WORKSPACE_KEY : normalizeWorkspacePath(conversation.workspace);
    const existing = map.get(key);
    if (existing) {
      existing.all.push(conversation);
      existing.totalCount += 1;
      if (conversation.updated_at > existing.latestUpdatedAt) {
        existing.latestUpdatedAt = conversation.updated_at;
      }
      continue;
    }
    map.set(key, {
      key,
      name: isDefault ? "默认工作区" : workspaceDisplayName(conversation.workspace),
      path: isDefault ? "" : conversation.workspace,
      isDefault,
      totalCount: 1,
      latestUpdatedAt: conversation.updated_at,
      all: [conversation],
    });
  }

  return Array.from(map.values())
    .sort((a, b) => b.latestUpdatedAt - a.latestUpdatedAt)
    .map(({ all, ...group }) => {
      const sorted = [...all].sort((a, b) => b.updated_at - a.updated_at);
      return {
        ...group,
        conversations: limitPerGroup === undefined ? sorted : sorted.slice(0, limitPerGroup),
      };
    });
}
