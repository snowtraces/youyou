// Real Wails 3 adapter. This module is the only place that invokes generated
// bindings or Wails runtime APIs; it never falls back to mock on failure.
import { Browser, Events } from "@wailsio/runtime";
import { Service } from "../../bindings/github.com/snowtraces/youyou/internal/api/index.js";
import type { YouyouApi, YouyouClient } from "./client";
import type { YouyouEvent } from "./types";

const realApi: YouyouApi = {
  CancelTask: (id) => Service.CancelTask(id),
  CreateConversation: (title) => Service.CreateConversation(title),
  CreateMemory: (input) => Service.CreateMemory(input),
  CreateTask: (input) => Service.CreateTask(input),
  CreateTaskFromMessage: (messageID) => Service.CreateTaskFromMessage(messageID),
  Dashboard: () => Service.Dashboard(),
  DecideApproval: (decision) => Service.DecideApproval(decision),
  DeleteConversation: (id) => Service.DeleteConversation(id),
  DeleteMemory: (id) => Service.DeleteMemory(id),
  DeleteModel: (id) => Service.DeleteModel(id),
  DeleteSchedule: (id) => Service.DeleteSchedule(id),
  DetectLocalProxies: () => Service.DetectLocalProxies(),
  GetConversation: (id) => Service.GetConversation(id),
  GetCUAStatus: () => Service.GetCUAStatus(),
  GetMemoryForest: () => Service.GetMemoryForest(),
  GetSettings: () => Service.GetSettings(),
  GetTaskDetail: (id) => Service.GetTaskDetail(id),
  GrantCUAApp: (taskID, target) => Service.GrantCUAApp(taskID, target),
  Health: () => Service.Health(),
  ListApprovals: (status, limit) => Service.ListApprovals(status, limit),
  ListConversations: (limit) => Service.ListConversations(limit),
  ListDevices: () => Service.ListDevices(),
  ListMemories: (filter) => Service.ListMemories(filter),
  ListMessages: (conversationID, limit) => Service.ListMessages(conversationID, limit),
  ListModels: () => Service.ListModels(),
  ListNotifications: (limit) => Service.ListNotifications(limit),
  ListScheduleRuns: (jobID, limit) => Service.ListScheduleRuns(jobID, limit),
  ListSchedules: () => Service.ListSchedules(),
  ListTasks: (limit, status, conversationID) => Service.ListTasks(limit, status, conversationID),
  ListTools: () => Service.ListTools(),
  MarkNotificationRead: (id) => Service.MarkNotificationRead(id),
  OpenTaskGeneratedFile: (taskID, path, reveal) => Service.OpenTaskGeneratedFile(taskID, path, reveal),
  PreviewTaskFile: (taskID, path) => Service.PreviewTaskFile(taskID, path),
  PauseTask: (id) => Service.PauseTask(id),
  PickWorkspaceFolder: (initialDir) => Service.PickWorkspaceFolder(initialDir),
  PrepareVoice: () => Service.PrepareVoice(),
  RebuildMemoryNode: (nodeID) => Service.RebuildMemoryNode(nodeID),
  ResetConversationWorkspace: (id) => Service.ResetConversationWorkspace(id),
  ResumeTask: (id) => Service.ResumeTask(id),
  RevokeCUAGrant: (taskID, scope) => Service.RevokeCUAGrant(taskID, scope),
  RunScheduleNow: (jobID) => Service.RunScheduleNow(jobID),
  SaveModel: (input) => Service.SaveModel(input),
  SaveSchedule: (input) => Service.SaveSchedule(input),
  SaveSettings: (input) => Service.SaveSettings(input),
  ScreenshotHTMLSnippet: (snippet) => Service.ScreenshotHTMLSnippet(snippet),
  SearchMessages: (query, limit) => Service.SearchMessages(query, limit),
  SendMessage: (input) => Service.SendMessage(input),
  SetConversationWorkspace: (id, workspace) => Service.SetConversationWorkspace(id, workspace),
  SetCUAEmergencyStop: (active, reason) => Service.SetCUAEmergencyStop(active, reason),
  SetDefaultModel: (id) => Service.SetDefaultModel(id),
  SetScheduleEnabled: (id, enabled) => Service.SetScheduleEnabled(id, enabled),
  SetToolEnabled: (name, enabled) => Service.SetToolEnabled(name, enabled),
  TestModel: (id) => Service.TestModel(id),
  TranscribeAudio: (audioBase64) => Service.TranscribeAudio(audioBase64),
  UpdateConversation: (id, title, pinned) => Service.UpdateConversation(id, title, pinned),
  UpdateMemory: (input) => Service.UpdateMemory(input),
  UpdateMemoryNode: (nodeID, status, pinned) => Service.UpdateMemoryNode(nodeID, status, pinned),
  VoiceStatus: () => Service.VoiceStatus(),
  Workspace: () => Service.Workspace(),
};

/** Unwraps the Wails event object and delivers the business envelope. */
function subscribe(listener: (event: YouyouEvent) => void): () => void {
  const off = Events.On("youyou:event", (event) => {
    const envelope = (event as { data?: unknown } | null)?.data;
    if (!envelope || typeof envelope !== "object") return;
    const candidate = envelope as Partial<YouyouEvent>;
    if (typeof candidate.type !== "string") return;
    listener(candidate as YouyouEvent);
  });
  return () => {
    try {
      off();
    } catch {
      // Listener may already have been removed while the WebView tears down.
    }
  };
}

function openExternalUrl(url: string): Promise<void> {
  return Browser.OpenURL(url);
}

export function createRealClient(): YouyouClient {
  return { kind: "wails", ...realApi, openExternalUrl, subscribe };
}
