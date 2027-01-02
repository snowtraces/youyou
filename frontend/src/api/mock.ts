// Browser-only demo backend selected exclusively by `?mock=1`. It mirrors the
// generated bindings' data shapes and simulates the real event-driven flows.
import {
  ApprovalStatus,
  CUAPermissionMode,
  RiskLevel,
  ScheduleType,
  StepStatus,
  TaskStatus,
  type AppSettings,
  type Approval,
  type ApprovalDecision,
  type Conversation,
  type DashboardSnapshot,
  type Device,
  type FilePreview,
  type HealthStatus,
  type Memory,
  type MemoryFilter,
  type MemoryForest,
  type MemoryInput,
  type MemoryNode,
  type MemoryTree,
  type MemoryTopic,
  type Message,
  type MessageInput,
  type ModelConfig,
  type ModelConfigInput,
  type Notification,
  type ScheduleInput,
  type ScheduleJob,
  type ScheduleRun,
  type SendMessageResult,
  type StepOutput,
  type Task,
  type TaskCreateInput,
  type TaskDetail,
  type TaskStep,
  type ToolDefinition,
  type ToolExecution,
} from "./types";
import type { YouyouApi, YouyouClient } from "./client";
import type { YouyouEvent } from "./types";
import { computeNextRun, createSeedState, type MockState, type ScheduleTiming } from "./mockSeed";
import type { Status as VoiceStatus } from "../../bindings/github.com/snowtraces/youyou/internal/voice/models.js";

const clone = <T,>(value: T): T => structuredClone(value);
const delay = (ms = 160) => new Promise<void>((resolve) => setTimeout(resolve, ms));
const ACTIVE_STATUSES = new Set<string>([
  TaskStatus.TaskPending,
  TaskStatus.TaskPlanning,
  TaskStatus.TaskRunning,
  TaskStatus.TaskWaitingApproval,
  TaskStatus.TaskWaitingInput,
  TaskStatus.TaskRetrying,
]);
const TERMINAL_STATUSES = new Set<string>([
  TaskStatus.TaskCompleted,
  TaskStatus.TaskFailed,
  TaskStatus.TaskCancelled,
]);
const RISKY_INTENT = /删除|清理|发送|重装|覆盖|执行命令|运行命令|webhook|rm\s|del\s|Remove-Item|Move-Item/i;

let sequence = 0;
const uid = (prefix: string) => {
  sequence += 1;
  return `${prefix}-${Date.now().toString(36)}-${sequence.toString(36)}`;
};

function titleFromContent(content: string): string {
  const compact = content.trim().replace(/\s+/g, " ");
  const chars = Array.from(compact);
  if (!chars.length) return "新对话";
  return chars.length <= 36 ? compact : `${chars.slice(0, 36).join("")}…`;
}

function excerpt(content: string, max = 58): string {
  const compact = content.trim().replace(/\s+/g, " ");
  const chars = Array.from(compact);
  return chars.length <= max ? compact : `${chars.slice(0, max).join("")}…`;
}

function stepOutputFor(step: TaskStep): unknown {
  const name = step.tool_name || "";
  if (name === "filesystem.search") return { matches: 2, files: ["docs\\release-notes.md", "notes\\weekly-meeting.md"] };
  if (name === "filesystem.read") return { lines: 64, characters: 2140 };
  if (name === "filesystem.list") return { files: ["weekly.md", "milestones.md"], directories: ["release", "archive"] };
  if (name === "filesystem.write") return "已写入目标文件并完成校验。";
  if (name === "powershell.run" || name === "shell.run") {
    return { exit_code: 0, stdout: "命令执行完成（演示输出）", stderr: "", timed_out: false };
  }
  if (name === "dsh.delegate" || name === "codex.delegate") return { summary: "已整理上下文并输出结构化结果。", items: 3 };
  if (name === "webhook.dispatch") return { delivered: 12, failed: 0, receipt_id: `receipt-${Date.now().toString(36)}` };
  return "步骤已完成。";
}

function mockGeneratedFilePath(execution: ToolExecution): string | null {
  if (
    execution.tool_name !== "filesystem.write" ||
    !["succeeded", "completed"].includes(execution.status.toLowerCase())
  ) {
    return null;
  }
  const output = execution.output;
  if (output && typeof output === "object" && !Array.isArray(output)) {
    const outputRecord = output as Record<string, unknown>;
    const data = outputRecord.data;
    if (data && typeof data === "object" && !Array.isArray(data)) {
      const path = (data as Record<string, unknown>).path;
      if (typeof path === "string" && path.trim()) return path.trim();
    }
    if (typeof outputRecord.path === "string" && outputRecord.path.trim()) {
      return outputRecord.path.trim();
    }
  }
  const inputPath = execution.input?.path;
  return typeof inputPath === "string" && inputPath.trim() ? inputPath.trim() : null;
}

function buildMockReply(content: string): string {
  return [
    "我已经完成了这轮整理，下面是可以直接推进的版本。",
    "",
    "### 处理结果",
    "",
    `- **原始目标**：${excerpt(content, 72)}`,
    "- **已做的检查**：确认当前对话与工作区上下文一致，并标记了需要人工判断的边界。",
    "- **建议下一步**：先推进第一项；如果涉及文件写入或外部发送，我会在执行前停下来请求审批。",
    "",
    "> 演示模式说明：这是浏览器 mock 生成的示例回复；桌面版中，此处内容由你配置的模型与本地工具执行后生成。",
  ].join("\n");
}

function buildScheduledReply(name: string, prompt: string): string {
  return [
    `## ${name} · 执行结果`,
    "",
    "本定时任务已按计划开始执行，并完成了一轮本地检查。",
    "",
    "### 本次摘要",
    "",
    `- **任务目标**：${excerpt(prompt, 72)}`,
    "- **项目记忆**：已读取最近更新的 3 条相关内容。",
    "- **待跟进事项**：有 2 个审批请求需要你判断，另有 1 项发布前检查正在进行。",
    "",
    "> 演示模式说明：定时任务的实际执行结果会写入任务记录，这里展示的是可交互的示例结果。",
  ].join("\n");
}

export class MockBackend implements YouyouClient, YouyouApi {
  readonly kind = "mock" as const;
  private s: MockState;
  private listeners = new Set<(event: YouyouEvent) => void>();
  private timers = new Map<string, ReturnType<typeof setTimeout>[]>();
  private voiceTimers: ReturnType<typeof setTimeout>[] = [];
  private voicePreparing = false;
  private transcribeCount = 0;
  private workspacePickCount = 0;
  private memoryNodeOverrides = new Map<string, { status: string; pinned: boolean }>();

  constructor() {
    this.s = createSeedState();
  }

  openExternalUrl = async (url: string): Promise<void> => {
    window.open(url, "_blank", "noopener,noreferrer");
  };

  subscribe = (listener: (event: YouyouEvent) => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  // ---------------------------------------------------------------------------
  // Events, notifications and small state helpers
  // ---------------------------------------------------------------------------

  private publish(
    type: string,
    payload: Record<string, unknown> | null = {},
    taskId = "",
    sessionId = "",
  ): void {
    const event: YouyouEvent = {
      id: uid("evt"),
      type,
      timestamp: Date.now(),
      payload,
      ...(taskId ? { task_id: taskId } : {}),
      ...(sessionId ? { session_id: sessionId } : {}),
    };
    for (const listener of [...this.listeners]) {
      listener(clone(event));
    }
  }

  private addEvent(taskId: string, type: string, payload: Record<string, unknown> | null = null): void {
    this.s.taskEvents.push({
      id: uid("evt"),
      task_id: taskId,
      type,
      payload,
      created_at: Date.now(),
    });
  }

  private addNotification(title: string, body: string, kind: string, taskId?: string): Notification {
    const notification: Notification = {
      id: uid("ntf"),
      title,
      body,
      kind,
      task_id: taskId,
      read: false,
      created_at: Date.now(),
    };
    this.s.notifications.unshift(notification);
    this.publish("notification.created", { notification: clone(notification) }, taskId ?? "");
    return notification;
  }

  private findTask(id: string): Task {
    const task = this.s.tasks.find((item) => item.id === id);
    if (!task) throw new Error("任务不存在或已被删除");
    return task;
  }

  private findStep(id: string): TaskStep | undefined {
    return this.s.steps.find((item) => item.id === id);
  }

  private findConversation(id: string): Conversation | undefined {
    return this.s.conversations.find((item) => item.id === id);
  }

  private defaultWorkspace(conversationId: string): string {
    const root = this.s.settings.workspace_root.replace(/[\\/]+$/, "");
    return `${root}\\${conversationId}`;
  }

  private voiceReady(): boolean {
    if (this.s.settings.asr_provider === "disabled") return false;
    if (this.s.settings.asr_provider === "command") return true;
    return this.s.voiceStatus.model_ready && this.s.voiceStatus.runtime_ready;
  }

  private computedHealth(): HealthStatus {
    const active = this.s.tasks.filter((task) => ACTIVE_STATUSES.has(task.status)).length;
    const pending = this.s.approvals.filter((item) => item.status === ApprovalStatus.ApprovalPending).length;
    this.s.health = {
      ...this.s.health,
      active_tasks: active,
      pending_approvals: pending,
      tools_registered: this.s.tools.length,
      model_configured: this.s.models.some((item) => item.is_default),
      asr_configured: this.voiceReady(),
    };
    return this.s.health;
  }

  private sortedTasks(): Task[] {
    return [...this.s.tasks].sort((a, b) => b.updated_at - a.updated_at);
  }

  private sortedConversations(): Conversation[] {
    return [...this.s.conversations].sort((a, b) => b.updated_at - a.updated_at);
  }

  private refreshConversation(conversationId: string, lastMessage?: string, timestamp = Date.now()): Conversation | undefined {
    const conversation = this.findConversation(conversationId);
    if (!conversation) return undefined;
    const count = this.s.messages.filter((message) => message.conversation_id === conversationId).length;
    conversation.message_count = count;
    conversation.updated_at = timestamp;
    if (lastMessage !== undefined) conversation.last_message = lastMessage.trim().slice(0, 160);
    this.publish("conversation.updated", { conversation: clone(conversation) }, "", conversationId);
    return conversation;
  }

  private addAssistantMessage(task: Task, content: string): Message | undefined {
    if (!task.conversation_id || !content.trim()) return undefined;
    if (!this.findConversation(task.conversation_id)) return undefined;
    const message: Message = {
      id: uid("msg"),
      conversation_id: task.conversation_id,
      role: "assistant",
      content,
      task_id: task.id,
      created_at: Date.now(),
    };
    this.s.messages.push(message);
    this.refreshConversation(task.conversation_id, content, message.created_at);
    this.publish("message.created", { message: clone(message) }, task.id, task.conversation_id);
    return message;
  }

  private schedule(taskId: string, ms: number, fn: () => void): void {
    const handle = setTimeout(fn, ms);
    const existing = this.timers.get(taskId) ?? [];
    existing.push(handle);
    this.timers.set(taskId, existing);
  }

  private clearTimers(taskId: string): void {
    for (const handle of this.timers.get(taskId) ?? []) clearTimeout(handle);
    this.timers.delete(taskId);
  }

  private updateScheduleRunsForTask(taskId: string, status: string): void {
    for (const run of this.s.scheduleRuns) {
      if (run.task_id !== taskId || ["completed", "failed", "cancelled"].includes(run.status)) continue;
      run.status = status;
      this.publish("schedule.run_updated", { status, run_id: run.id, task_id: taskId }, taskId);
    }
  }

  // ---------------------------------------------------------------------------
  // Task planning and simulation
  // ---------------------------------------------------------------------------

  private buildPlanSteps(content: string): Array<{
    title: string;
    type: string;
    tool: string;
    input: Record<string, unknown> | null;
    risk: RiskLevel;
  }> {
    if (RISKY_INTENT.test(content)) {
      return [
        {
          title: "理解请求并识别影响范围",
          type: "tool",
          tool: "filesystem.search",
          input: { query: excerpt(content, 40), path: "D:\\Workbench" },
          risk: RiskLevel.RiskL0,
        },
        {
          title: "执行需要授权的高影响操作",
          type: "tool",
          tool: "powershell.run",
          input: {
            command: `# 根据以下请求生成的示例命令\n# ${excerpt(content, 70)}\nWrite-Output "请求的操作已完成（演示）"`,
            working_dir: "D:\\Workbench",
            timeout_ms: 120000,
          },
          risk: RiskLevel.RiskL3,
        },
      ];
    }
    return [
      {
        title: "理解请求并整理上下文",
        type: "tool",
        tool: "dsh.delegate",
        input: { task: excerpt(content, 80), workspace: "D:\\Workbench" },
        risk: RiskLevel.RiskL1,
      },
      {
        title: "检查本地资料与约束",
        type: "tool",
        tool: "filesystem.search",
        input: { query: excerpt(content, 32), path: "D:\\Workbench" },
        risk: RiskLevel.RiskL0,
      },
      { title: "生成最终回复", type: "reason", tool: "", input: null, risk: RiskLevel.RiskL0 },
    ];
  }

  private createTaskRecord(params: {
    title: string;
    description: string;
    source: string;
    taskType: string;
    conversationId?: string;
    risky?: boolean;
  }): Task {
    const now = Date.now();
    const taskId = uid("task");
    const conversation = params.conversationId ? this.findConversation(params.conversationId) : undefined;
    const workspacePath = conversation?.workspace || this.defaultWorkspace(taskId);
    const planSteps = this.buildPlanSteps(params.description);
    const task: Task = {
      id: taskId,
      conversation_id: params.conversationId,
      title: params.title,
      description: params.description,
      status: TaskStatus.TaskPlanning,
      source: params.source,
      task_type: params.taskType,
      workspace: workspacePath,
      current_step_id: undefined,
      plan: {
        goal: excerpt(params.description, 110),
        steps: planSteps.map((item, index) => ({
          id: `${taskId}-step-${index + 1}`,
          title: item.title,
          type: item.type,
          tool: item.tool,
          input: item.input,
        })),
      },
      tools: planSteps.map((item) => item.tool).filter(Boolean),
      model_config_id: this.s.models.find((item) => item.is_default)?.id,
      created_at: now,
      updated_at: now,
      started_at: undefined,
      completed_at: undefined,
    };
    const steps: TaskStep[] = planSteps.map((item, index) => ({
      id: `${taskId}-step-${index + 1}`,
      task_id: taskId,
      sequence: index + 1,
      title: item.title,
      step_type: item.type,
      tool_name: item.tool || undefined,
      status: StepStatus.StepPending,
      input: item.input,
      risk_level: item.risk,
      attempt: 0,
      execution_id: item.tool ? uid("exec") : undefined,
    }));
    this.s.tasks.unshift(task);
    this.s.steps.push(...steps);
    this.addEvent(taskId, "task.created", { source: params.source, conversation_id: params.conversationId ?? "" });
    this.publish("task.created", { task_id: taskId, title: task.title }, taskId, params.conversationId);
    this.addEvent(taskId, "task.planned", { steps: steps.length });
    this.publish("task.planned", { task_id: taskId, steps: steps.length }, taskId, params.conversationId);
    return task;
  }

  private startStepExecution(step: TaskStep, now: number): ToolExecution | undefined {
    if (!step.tool_name || !step.execution_id) return undefined;
    let execution = this.s.executions.find((item) => item.id === step.execution_id);
    if (!execution) {
      execution = {
        id: step.execution_id,
        task_id: step.task_id,
        step_id: step.id,
        tool_name: step.tool_name,
        status: "running",
        input: step.input ?? null,
        risk_level: step.risk_level,
        attempt: step.attempt,
        started_at: now,
      };
      this.s.executions.push(execution);
    } else {
      execution.status = "running";
      execution.output = undefined;
      execution.error_message = undefined;
      execution.completed_at = undefined;
      execution.started_at = now;
      execution.attempt = step.attempt;
      execution.input = step.input ?? null;
    }
    return execution;
  }

  private requestApprovalForStep(task: Task, step: TaskStep): void {
    const now = Date.now();
    const risk = step.risk_level;
    const reason =
      risk >= RiskLevel.RiskL4
        ? "该操作会向外部对象发送消息或产生不可撤销的外部影响，每次执行都需要人工确认。"
        : "该操作可能删除、覆盖或移动本地文件，属于高影响动作，需要你核对后显式授权。";
    const summary = `${step.title}（工具：${step.tool_name || "未指定"}）`;
    const approval: Approval = {
      id: uid("appr"),
      task_id: task.id,
      step_id: step.id,
      execution_id: step.execution_id ?? "",
      tool_name: step.tool_name || "unknown",
      risk_level: risk,
      reason,
      summary,
      input: step.input ?? null,
      status: ApprovalStatus.ApprovalPending,
      requested_at: now,
    };
    this.s.approvals.unshift(approval);
    step.status = StepStatus.StepWaitingApproval;
    step.started_at = step.started_at ?? now;
    step.error_message = undefined;
    const execution = this.s.executions.find((item) => item.id === step.execution_id);
    if (execution) {
      execution.status = "waiting_approval";
      execution.started_at = execution.started_at ?? now;
    } else if (step.tool_name && step.execution_id) {
      this.s.executions.push({
        id: step.execution_id,
        task_id: task.id,
        step_id: step.id,
        tool_name: step.tool_name,
        status: "waiting_approval",
        input: step.input ?? null,
        risk_level: step.risk_level,
        attempt: Math.max(1, step.attempt),
        started_at: now,
      });
    }
    task.status = TaskStatus.TaskWaitingApproval;
    task.current_step_id = step.id;
    task.updated_at = now;
    this.addEvent(task.id, "approval.requested", {
      approval_id: approval.id,
      step_id: step.id,
      tool: approval.tool_name,
      risk: approval.risk_level,
    });
    this.publish("approval.requested", { approval: clone(approval), task_id: task.id, step_id: step.id }, task.id, task.conversation_id ?? "");
    this.addEvent(task.id, "task.waiting_approval", { step_id: step.id, approval_id: approval.id });
    this.publish("task.waiting_approval", { task_id: task.id, step_id: step.id, approval_id: approval.id }, task.id, task.conversation_id ?? "");
    this.addNotification("等待你的审批", `「${task.title}」需要你确认 ${approval.tool_name} 操作。`, "approval", task.id);
  }

  private stepNeedsApproval(step: TaskStep): boolean {
    if (step.risk_level < RiskLevel.RiskL3) return false;
    return !this.s.approvals.some(
      (approval) =>
        approval.step_id === step.id &&
        (approval.status === ApprovalStatus.ApprovalApproved || approval.status === ApprovalStatus.ApprovalPending),
    );
  }

  private runSteps(
    taskId: string,
    todo: TaskStep[],
    index: number,
    finalContent: string,
    delayMs: number,
    skipApprovalGate = false,
  ): void {
    this.schedule(taskId, delayMs, () => {
      let task = this.s.tasks.find((item) => item.id === taskId);
      if (!task || task.status !== TaskStatus.TaskRunning) return;
      const step = todo[index];
      if (!step) {
        this.finishTask(taskId, finalContent);
        return;
      }
      if (!skipApprovalGate && this.stepNeedsApproval(step)) {
        this.requestApprovalForStep(task, step);
        return;
      }
      const now = Date.now();
      task.current_step_id = step.id;
      task.updated_at = now;
      step.status = StepStatus.StepRunning;
      step.attempt = step.attempt > 0 ? step.attempt + 1 : 1;
      step.started_at = now;
      step.completed_at = undefined;
      step.error_message = undefined;
      step.output = undefined;
      if (step.tool_name && !step.execution_id) step.execution_id = uid("exec");
      this.startStepExecution(step, now);
      this.addEvent(taskId, "task.step.started", { step_id: step.id, tool: step.tool_name ?? "" });
      this.publish("task.step.started", { step_id: step.id, tool: step.tool_name ?? "" }, taskId, task.conversation_id ?? "");

      this.schedule(taskId, 540, () => {
        task = this.s.tasks.find((item) => item.id === taskId);
        if (!task || task.status !== TaskStatus.TaskRunning) return;
        const doneAt = Date.now();
        const output = stepOutputFor(step);
        step.status = StepStatus.StepCompleted;
        step.output = output;
        step.completed_at = doneAt;
        const execution = this.s.executions.find((item) => item.id === step.execution_id);
        if (execution) {
          execution.status = "completed";
          execution.output = output;
          execution.completed_at = doneAt;
        }
        task.updated_at = doneAt;
        this.addEvent(taskId, "task.step.completed", { step_id: step.id, status: "COMPLETED" });
        this.publish("task.step.completed", { step_id: step.id, tool: step.tool_name ?? "" }, taskId, task.conversation_id ?? "");
        if (index + 1 < todo.length) {
          this.runSteps(taskId, todo, index + 1, finalContent, 140, skipApprovalGate);
        } else {
          this.schedule(taskId, 180, () => this.finishTask(taskId, finalContent));
        }
      });
    });
  }

  private kickoffTask(taskId: string, finalContent: string, initialDelay = 320): void {
    this.clearTimers(taskId);
    const task = this.s.tasks.find((item) => item.id === taskId);
    if (!task) return;
    const todo = this.s.steps
      .filter((step) => step.task_id === taskId)
      .sort((a, b) => a.sequence - b.sequence)
      .filter((step) => ![StepStatus.StepCompleted, StepStatus.StepSkipped, StepStatus.StepCancelled].includes(step.status));
    this.schedule(taskId, initialDelay, () => {
      const current = this.s.tasks.find((item) => item.id === taskId);
      if (!current || ![TaskStatus.TaskPlanning, TaskStatus.TaskPending].includes(current.status)) return;
      const now = Date.now();
      current.status = TaskStatus.TaskRunning;
      current.started_at = current.started_at ?? now;
      current.updated_at = now;
      this.addEvent(taskId, "task.started", { status: TaskStatus.TaskRunning });
      this.publish("task.started", { task_id: taskId, status: TaskStatus.TaskRunning }, taskId, current.conversation_id ?? "");
      this.runSteps(taskId, todo, 0, finalContent, 0);
    });
  }

  private finishTask(taskId: string, content: string): void {
    const task = this.s.tasks.find((item) => item.id === taskId);
    if (!task || TERMINAL_STATUSES.has(task.status)) return;
    this.clearTimers(taskId);
    const now = Date.now();
    const taskSteps = this.s.steps.filter((step) => step.task_id === taskId).sort((a, b) => a.sequence - b.sequence);
    const outputs: StepOutput[] = taskSteps.map((step) => ({
      step_id: step.id,
      title: step.title,
      tool_name: step.tool_name,
      output: typeof step.output === "string" ? step.output : step.output == null ? "" : JSON.stringify(step.output),
      success: step.status === StepStatus.StepCompleted,
    }));
    task.status = TaskStatus.TaskCompleted;
    task.current_step_id = undefined;
    task.completed_at = now;
    task.updated_at = now;
    task.error_message = undefined;
    task.result = { status: TaskStatus.TaskCompleted, content, outputs, finished_at: now };
    this.addEvent(taskId, "task.completed", { status: TaskStatus.TaskCompleted, completed_steps: outputs.filter((item) => item.success).length });
    this.publish("task.completed", { task_id: taskId, status: TaskStatus.TaskCompleted, completed_steps: outputs.filter((item) => item.success).length }, taskId, task.conversation_id ?? "");
    this.updateScheduleRunsForTask(taskId, "completed");
    this.addAssistantMessage(task, content);
    const isScheduled = task.source.startsWith("schedule:");
    this.addNotification(
      isScheduled ? `定时任务 · ${task.title}` : "任务完成",
      isScheduled ? `「${task.title}」已执行完成，点击查看结果。` : `「${task.title}」已完成，可以查看结果了。`,
      "success",
      taskId,
    );
  }

  private failTask(taskId: string, errorMessage: string, content: string): void {
    const task = this.s.tasks.find((item) => item.id === taskId);
    if (!task || TERMINAL_STATUSES.has(task.status)) return;
    this.clearTimers(taskId);
    const now = Date.now();
    const taskSteps = this.s.steps.filter((step) => step.task_id === taskId).sort((a, b) => a.sequence - b.sequence);
    for (const step of taskSteps) {
      if (step.status === StepStatus.StepRunning || step.status === StepStatus.StepWaitingApproval || step.status === StepStatus.StepRetrying) {
        step.status = StepStatus.StepFailed;
        step.error_message = errorMessage;
        step.completed_at = now;
      } else if (step.status === StepStatus.StepPending) {
        step.status = StepStatus.StepSkipped;
        step.completed_at = now;
      }
    }
    for (const execution of this.s.executions.filter((item) => item.task_id === taskId)) {
      if (execution.status === "running" || execution.status === "waiting_approval") {
        execution.status = "failed";
        execution.error_message = errorMessage;
        execution.completed_at = now;
      }
    }
    task.status = TaskStatus.TaskFailed;
    task.error_message = errorMessage;
    task.completed_at = now;
    task.updated_at = now;
    task.result = {
      status: TaskStatus.TaskFailed,
      content,
      outputs: taskSteps.map((step) => ({
        step_id: step.id,
        title: step.title,
        tool_name: step.tool_name,
        output: typeof step.output === "string" ? step.output : step.output == null ? "" : JSON.stringify(step.output),
        success: step.status === StepStatus.StepCompleted,
      })),
      error: errorMessage,
      finished_at: now,
    };
    this.addEvent(taskId, "task.failed", { status: TaskStatus.TaskFailed, error: errorMessage });
    this.publish("task.failed", { task_id: taskId, status: TaskStatus.TaskFailed, error: errorMessage }, taskId, task.conversation_id ?? "");
    this.updateScheduleRunsForTask(taskId, "failed");
    this.addAssistantMessage(task, content);
    this.addNotification("任务失败", `「${task.title}」执行失败：${errorMessage}`, "error", taskId);
  }

  private finalContentForTask(task: Task): string {
    if (task.source.startsWith("schedule:")) return buildScheduledReply(task.title, task.description);
    return buildMockReply(task.description);
  }

  // ---------------------------------------------------------------------------
  // Dashboard, conversations and messages
  // ---------------------------------------------------------------------------

  async Dashboard(): Promise<DashboardSnapshot> {
    await delay(180);
    const health = clone(this.computedHealth());
    return clone({
      health,
      conversations: this.sortedConversations(),
      tasks: this.sortedTasks(),
      memories: [...this.s.memories].filter((item) => item.status === "active").sort((a, b) => b.updated_at - a.updated_at),
      schedules: [...this.s.schedules],
      tools: [...this.s.tools].sort((a, b) => a.name.localeCompare(b.name)),
      approvals: [...this.s.approvals].sort((a, b) => b.requested_at - a.requested_at),
      models: [...this.s.models],
      settings: this.s.settings,
      notifications: [...this.s.notifications].sort((a, b) => b.created_at - a.created_at),
    });
  }

  async Health(): Promise<HealthStatus> {
    await delay(80);
    return clone(this.computedHealth());
  }

  async ListConversations(limit: number): Promise<Conversation[]> {
    await delay(100);
    return clone(this.sortedConversations().slice(0, limit > 0 ? limit : 100));
  }

  async GetConversation(id: string): Promise<Conversation | null> {
    await delay(90);
    const conversation = this.findConversation(id);
    return conversation ? clone(conversation) : null;
  }

  async CreateConversation(title: string): Promise<Conversation> {
    await delay(120);
    const now = Date.now();
    const conversationId = uid("conv");
    const conversation: Conversation = {
      id: conversationId,
      title: title.trim() || "新对话",
      pinned: false,
      last_message: "",
      message_count: 0,
      workspace: this.defaultWorkspace(conversationId),
      workspace_is_default: true,
      created_at: now,
      updated_at: now,
    };
    this.s.conversations.unshift(conversation);
    this.publish("conversation.created", { conversation: clone(conversation) }, "", conversation.id);
    return clone(conversation);
  }

  async PickWorkspaceFolder(_initialDir: string): Promise<string> {
    await delay(120);
    const candidates = ["D:\\Workbench\\youyou", "D:\\Workbench\\notes", "D:\\Workbench\\release"];
    const picked = candidates[this.workspacePickCount % candidates.length];
    this.workspacePickCount += 1;
    return picked;
  }

  async SetConversationWorkspace(id: string, workspace: string): Promise<Conversation> {
    await delay(120);
    const conversation = this.findConversation(id);
    if (!conversation) throw new Error("对话不存在或已被删除");
    const value = workspace.trim();
    if (!value) throw new Error("请选择工作区文件夹");
    conversation.workspace = value;
    conversation.workspace_is_default = false;
    this.publish("conversation.updated", { conversation: clone(conversation) }, "", id);
    return clone(conversation);
  }

  async ResetConversationWorkspace(id: string): Promise<Conversation> {
    await delay(120);
    const conversation = this.findConversation(id);
    if (!conversation) throw new Error("对话不存在或已被删除");
    conversation.workspace = this.defaultWorkspace(conversation.id);
    conversation.workspace_is_default = true;
    this.publish("conversation.updated", { conversation: clone(conversation) }, "", id);
    return clone(conversation);
  }

  async UpdateConversation(id: string, title: string, pinned: boolean): Promise<Conversation> {
    await delay(120);
    const conversation = this.findConversation(id);
    if (!conversation) throw new Error("对话不存在或已被删除");
    if (!title.trim()) throw new Error("对话标题不能为空");
    conversation.title = title.trim().slice(0, 80);
    conversation.pinned = Boolean(pinned);
    conversation.updated_at = Date.now();
    this.publish("conversation.updated", { conversation: clone(conversation) }, "", id);
    return clone(conversation);
  }

  async DeleteConversation(id: string): Promise<void> {
    await delay(130);
    if (!this.findConversation(id)) throw new Error("对话不存在或已被删除");
    this.s.conversations = this.s.conversations.filter((item) => item.id !== id);
    this.s.messages = this.s.messages.filter((item) => item.conversation_id !== id);
    for (const task of this.s.tasks) {
      if (task.conversation_id === id) task.conversation_id = undefined;
    }
    this.publish("conversation.deleted", { conversation_id: id }, "", id);
  }

  async ListMessages(conversationID: string, limit: number): Promise<Message[]> {
    await delay(110);
    if (!this.findConversation(conversationID)) throw new Error("对话不存在或已被删除");
    const items = this.s.messages
      .filter((item) => item.conversation_id === conversationID)
      .sort((a, b) => a.created_at - b.created_at);
    return clone(limit > 0 ? items.slice(-limit) : items);
  }

  async SearchMessages(query: string, limit: number): Promise<Message[]> {
    await delay(130);
    const needle = query.trim().toLowerCase();
    if (!needle) return [];
    return clone(
      this.s.messages
        .filter((item) => item.content.toLowerCase().includes(needle))
        .sort((a, b) => b.created_at - a.created_at)
        .slice(0, limit > 0 ? limit : 50),
    );
  }

  async SendMessage(input: MessageInput): Promise<SendMessageResult> {
    await delay(230);
    const content = input.content.trim();
    if (!content) throw new Error("消息内容不能为空");
    if (Array.from(content).length > 20000) throw new Error("消息内容过长（最多 20000 个字符）");

    let conversation: Conversation | undefined;
    if (input.conversation_id) {
      conversation = this.findConversation(input.conversation_id);
      if (!conversation) throw new Error("对话不存在或已被删除");
    } else {
      const now = Date.now();
      const conversationId = uid("conv");
      conversation = {
        id: conversationId, title: "新对话", pinned: false, last_message: "", message_count: 0,
        workspace: this.defaultWorkspace(conversationId), workspace_is_default: true,
        created_at: now, updated_at: now,
      };
      this.s.conversations.unshift(conversation);
      this.publish("conversation.created", { conversation: clone(conversation) }, "", conversation.id);
    }

    const now = Date.now();
    const userMessage: Message = {
      id: uid("msg"), conversation_id: conversation.id, role: "user", content, created_at: now,
    };
    this.s.messages.push(userMessage);
    if (conversation.title === "新对话") conversation.title = titleFromContent(content);
    const task = this.createTaskRecord({
      title: titleFromContent(content),
      description: content,
      source: "chat",
      taskType: "chat",
      conversationId: conversation.id,
      risky: RISKY_INTENT.test(content),
    });
    userMessage.task_id = task.id;
    this.refreshConversation(conversation.id, content, now);
    this.publish("message.created", { message: clone(userMessage) }, task.id, conversation.id);
    this.kickoffTask(task.id, buildMockReply(content), 320);
    return clone({ user_message: userMessage, task });
  }

  async CreateTask(input: TaskCreateInput): Promise<Task> {
    await delay(160);
    if (!input.title.trim()) throw new Error("任务标题不能为空");
    if (!input.description.trim()) throw new Error("任务描述不能为空");
    const now = Date.now();
    const task: Task = {
      id: uid("task"),
      conversation_id: input.conversation_id,
      title: input.title.trim(),
      description: input.description.trim(),
      status: TaskStatus.TaskPending,
      source: input.source?.trim() || "task",
      task_type: input.task_type?.trim() || "task",
      model_config_id: input.model_config_id,
      workspace: this.findConversation(input.conversation_id ?? "")?.workspace,
      created_at: now,
      updated_at: now,
      tools: [],
      plan: { goal: input.description.trim(), steps: [] },
    };
    this.s.tasks.unshift(task);
    this.addEvent(task.id, "task.created", { source: task.source });
    this.publish("task.created", { task_id: task.id, title: task.title }, task.id, task.conversation_id ?? "");
    return clone(task);
  }

  async CreateTaskFromMessage(messageID: string): Promise<Task | null> {
    await delay(180);
    const message = this.s.messages.find((item) => item.id === messageID);
    if (!message) throw new Error("消息不存在或已被删除");
    if (message.task_id) {
      const existing = this.s.tasks.find((item) => item.id === message.task_id);
      if (existing) return clone(existing);
    }
    const task = this.createTaskRecord({
      title: titleFromContent(message.content),
      description: message.content,
      source: "conversation",
      taskType: "conversation",
      conversationId: message.conversation_id,
      risky: RISKY_INTENT.test(message.content),
    });
    message.task_id = task.id;
    this.publish("message.updated", { message: clone(message) }, task.id, message.conversation_id);
    this.kickoffTask(task.id, buildMockReply(message.content), 320);
    return clone(task);
  }

  // ---------------------------------------------------------------------------
  // Task detail, approvals and state transitions
  // ---------------------------------------------------------------------------

  async ListTasks(limit: number, status: string, conversationID: string): Promise<Task[]> {
    await delay(110);
    const raw = (status || "").trim();
    let allowed: Set<string> | null = null;
    if (raw && raw !== "all") {
      if (raw === "active") {
        allowed = new Set([
          TaskStatus.TaskPending, TaskStatus.TaskPlanning, TaskStatus.TaskRunning,
          TaskStatus.TaskWaitingApproval, TaskStatus.TaskWaitingInput, TaskStatus.TaskPaused, TaskStatus.TaskRetrying,
        ]);
      } else {
        allowed = new Set(raw.split(",").map((item) => item.trim().toUpperCase()).filter(Boolean));
      }
    }
    const items = this.sortedTasks().filter(
      (task) => (!conversationID || task.conversation_id === conversationID) && (!allowed || allowed.has(task.status)),
    );
    return clone(items.slice(0, limit > 0 ? limit : 200));
  }

  async GetTaskDetail(id: string): Promise<TaskDetail | null> {
    await delay(120);
    const task = this.s.tasks.find((item) => item.id === id);
    if (!task) return null;
    const executions = this.s.executions
      .filter((item) => item.task_id === id)
      .sort((a, b) => a.started_at - b.started_at);
    return clone({
      task,
      steps: this.s.steps.filter((item) => item.task_id === id).sort((a, b) => a.sequence - b.sequence),
      events: this.s.taskEvents.filter((item) => item.task_id === id).sort((a, b) => a.created_at - b.created_at),
      approvals: this.s.approvals.filter((item) => item.task_id === id).sort((a, b) => b.requested_at - a.requested_at),
      executions,
      generated_files: Array.from(
        new Set(executions.map(mockGeneratedFilePath).filter((path): path is string => Boolean(path))),
      ),
    });
  }

  async OpenTaskGeneratedFile(_taskID: string, _path: string, _reveal: boolean): Promise<void> {
    await delay(80);
  }

  async PreviewTaskFile(_taskID: string, path: string): Promise<FilePreview> {
    await delay(140);
    const name = path.split(/[\\/]/).pop() || path;
    const ext = name.toLowerCase().slice(name.lastIndexOf("."));
    const makeSvgDataUrl = (label: string, accent: string) => {
      const safeLabel = label.replace(/[<>&"']/g, "");
      const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="960" height="600" viewBox="0 0 960 600"><rect width="960" height="600" fill="#f8fafc"/><rect x="36" y="36" width="888" height="528" rx="18" fill="#ffffff" stroke="#e2e8f0" stroke-width="2"/><rect x="64" y="68" width="180" height="18" rx="9" fill="${accent}" opacity="0.2"/><rect x="64" y="108" width="420" height="28" rx="8" fill="#0f172a"/><rect x="64" y="156" width="832" height="220" rx="12" fill="#f1f5f9"/><text x="480" y="274" text-anchor="middle" font-family="sans-serif" font-size="24" fill="#334155">${safeLabel}</text><rect x="64" y="408" width="260" height="120" rx="10" fill="#eff6ff"/><rect x="348" y="408" width="260" height="120" rx="10" fill="#f0fdf4"/><rect x="632" y="408" width="264" height="120" rx="10" fill="#fefce8"/></svg>`;
      return `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`;
    };
    if ([".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg"].includes(ext)) {
      return {
        kind: "image",
        name,
        path,
        mime_type: "image/svg+xml",
        data_url: makeSvgDataUrl(`图片预览 · ${name}`, "#2563eb"),
        size_bytes: 24576,
      };
    }
    if ([".html", ".htm"].includes(ext)) {
      return {
        kind: "html_screenshot",
        name,
        path,
        mime_type: "image/png",
        data_url: makeSvgDataUrl(`HTML 截图预览 · ${name}`, "#0d9488"),
        size_bytes: 86420,
        width: 1280,
        height: 800,
      };
    }
    return {
      kind: "text",
      name,
      path,
      mime_type: "text/plain",
      content: `// 演示预览内容：${name}\n一切正常。`,
      size_bytes: 128,
    };
  }

  async ScreenshotHTMLSnippet(snippet: string): Promise<FilePreview> {
    await delay(180);
    const title = snippet.includes("<svg") ? "SVG 截图预览（演示）" : "HTML 截图预览（演示）";
    const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="960" height="540" viewBox="0 0 960 540"><rect width="960" height="540" fill="#f8fafc"/><rect x="32" y="32" width="896" height="476" rx="16" fill="#ffffff" stroke="#cbd5e1" stroke-width="2"/><text x="480" y="250" text-anchor="middle" font-family="sans-serif" font-size="26" font-weight="600" fill="#0f172a">${title}</text><text x="480" y="294" text-anchor="middle" font-family="sans-serif" font-size="16" fill="#64748b">代码长度 ${snippet.length} 字符 · 真实桌面端由无头浏览器渲染为 PNG</text></svg>`;
    return {
      kind: "html_screenshot",
      name: "html-preview.png",
      mime_type: "image/png",
      data_url: `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`,
      size_bytes: snippet.length * 4,
      width: 1280,
      height: 800,
    };
  }

  async ListApprovals(status: string, limit: number): Promise<Approval[]> {
    await delay(110);
    const wanted = (status || "").trim();
    const items = this.s.approvals
      .filter((item) => !wanted || wanted === "all" || item.status === wanted)
      .sort((a, b) => b.requested_at - a.requested_at);
    return clone(items.slice(0, limit > 0 ? limit : 100));
  }

  async DecideApproval(decision: ApprovalDecision): Promise<Approval> {
    await delay(230);
    const approval = this.s.approvals.find((item) => item.id === decision.approval_id);
    if (!approval) throw new Error("审批不存在或已被删除");
    if (approval.status !== ApprovalStatus.ApprovalPending) {
      throw new Error(`审批已处理，当前状态 ${approval.status}`);
    }
    const task = this.findTask(approval.task_id);
    if (task.status !== TaskStatus.TaskWaitingApproval) {
      throw new Error(`任务当前不在等待审批状态（${task.status}）`);
    }
    const reason = decision.reason?.trim() || (decision.approved ? "用户批准" : "用户拒绝");
    const now = Date.now();
    approval.status = decision.approved ? ApprovalStatus.ApprovalApproved : ApprovalStatus.ApprovalRejected;
    approval.decision_reason = reason;
    approval.decided_at = now;
    const step = this.findStep(approval.step_id);
    const execution = this.s.executions.find((item) => item.id === approval.execution_id);
    if (!decision.approved) {
      this.addEvent(task.id, "approval.rejected", {
        approval_id: approval.id, task_id: task.id, step_id: approval.step_id,
        execution_id: approval.execution_id, tool: approval.tool_name, reason,
      });
      this.publish("approval.rejected", {
        approval_id: approval.id, task_id: task.id, step_id: approval.step_id,
        execution_id: approval.execution_id, tool: approval.tool_name, reason,
      }, task.id, task.conversation_id ?? "");
      const error = `审批被拒绝：${reason}`;
      if (step) {
        step.status = StepStatus.StepFailed;
        step.error_message = error;
        step.completed_at = now;
      }
      if (execution) {
        execution.status = "rejected";
        execution.error_message = error;
        execution.completed_at = now;
        execution.output = { success: false, error };
      }
      this.failTask(task.id, error, `任务未能完成：${error}。`);
      return clone(approval);
    }

    this.addEvent(task.id, "approval.approved", {
      approval_id: approval.id, task_id: task.id, step_id: approval.step_id,
      execution_id: approval.execution_id, tool: approval.tool_name, reason,
    });
    this.publish("approval.approved", {
      approval_id: approval.id, task_id: task.id, step_id: approval.step_id,
      execution_id: approval.execution_id, tool: approval.tool_name, reason,
    }, task.id, task.conversation_id ?? "");
    task.status = TaskStatus.TaskRunning;
    task.updated_at = now;
    task.current_step_id = approval.step_id;
    if (step) {
      step.status = StepStatus.StepPending;
      step.error_message = undefined;
      step.completed_at = undefined;
    }
    const todo = this.s.steps
      .filter((item) => item.task_id === task.id)
      .sort((a, b) => a.sequence - b.sequence)
      .filter((item) => item.id === approval.step_id || [StepStatus.StepPending, StepStatus.StepRetrying].includes(item.status));
    this.runSteps(task.id, todo, 0, this.finalContentForTask(task), 200);
    return clone(approval);
  }

  async CancelTask(id: string): Promise<Task> {
    await delay(160);
    const task = this.findTask(id);
    if (task.status === TaskStatus.TaskCancelled) return clone(task);
    if (TERMINAL_STATUSES.has(task.status)) throw new Error(`任务已处于终态 ${task.status}，不能取消`);
    this.clearTimers(id);
    const now = Date.now();
    for (const approval of this.s.approvals.filter((item) => item.task_id === id && item.status === ApprovalStatus.ApprovalPending)) {
      approval.status = ApprovalStatus.ApprovalCancelled;
      approval.decision_reason = "任务已取消";
      approval.decided_at = now;
      this.addEvent(id, "approval.cancelled", { approval_id: approval.id, task_id: id, reason: "任务已取消" });
      this.publish("approval.cancelled", { approval_id: approval.id, task_id: id, reason: "任务已取消" }, id, task.conversation_id ?? "");
    }
    for (const step of this.s.steps.filter((item) => item.task_id === id)) {
      if ([StepStatus.StepRunning, StepStatus.StepWaitingApproval, StepStatus.StepRetrying].includes(step.status)) {
        step.status = StepStatus.StepCancelled;
        step.error_message = "任务已取消";
        step.completed_at = now;
      } else if (step.status === StepStatus.StepPending) {
        step.status = StepStatus.StepSkipped;
        step.error_message = "任务已取消";
        step.completed_at = now;
      }
    }
    for (const execution of this.s.executions.filter((item) => item.task_id === id)) {
      if (execution.status === "running" || execution.status === "waiting_approval") {
        execution.status = "cancelled";
        execution.error_message = "任务已取消";
        execution.completed_at = now;
      }
    }
    task.status = TaskStatus.TaskCancelled;
    task.current_step_id = undefined;
    task.completed_at = now;
    task.updated_at = now;
    task.result = { status: TaskStatus.TaskCancelled, content: "任务已取消。", outputs: [], finished_at: now };
    this.addEvent(id, "task.cancelled", { reason: "用户取消", status: TaskStatus.TaskCancelled });
    this.publish("task.cancelled", { task_id: id, status: TaskStatus.TaskCancelled, reason: "用户取消" }, id, task.conversation_id ?? "");
    this.updateScheduleRunsForTask(id, "cancelled");
    this.addAssistantMessage(task, "任务已取消。");
    this.addNotification("任务已取消", `「${task.title}」已取消。`, "info", id);
    return clone(task);
  }

  async PauseTask(id: string): Promise<Task> {
    await delay(150);
    const task = this.findTask(id);
    if (task.status !== TaskStatus.TaskRunning && task.status !== TaskStatus.TaskRetrying) {
      throw new Error(`只有执行中或重试中的任务可以暂停，当前状态 ${task.status}`);
    }
    const now = Date.now();
    this.clearTimers(id);
    task.status = TaskStatus.TaskPaused;
    task.updated_at = now;
    this.addEvent(id, "task.paused", { from: TaskStatus.TaskRunning, to: TaskStatus.TaskPaused, reason: "用户暂停" });
    this.publish("task.paused", { task_id: id, status: TaskStatus.TaskPaused }, id, task.conversation_id ?? "");
    return clone(task);
  }

  async ResumeTask(id: string): Promise<Task> {
    await delay(150);
    const task = this.findTask(id);
    if (task.status !== TaskStatus.TaskPaused && task.status !== TaskStatus.TaskWaitingInput) {
      throw new Error(`只有已暂停或等待输入的任务可以继续，当前状态 ${task.status}`);
    }
    const now = Date.now();
    this.clearTimers(id);
    task.status = TaskStatus.TaskRunning;
    task.updated_at = now;
    task.completed_at = undefined;
    const steps = this.s.steps.filter((item) => item.task_id === id).sort((a, b) => a.sequence - b.sequence);
    for (const step of steps) {
      if ([StepStatus.StepRunning, StepStatus.StepRetrying, StepStatus.StepWaitingApproval].includes(step.status)) {
        step.status = StepStatus.StepPending;
        step.execution_id = uid("exec");
        step.output = undefined;
        step.error_message = undefined;
        step.started_at = undefined;
        step.completed_at = undefined;
      }
    }
    const todo = steps.filter((step) => [StepStatus.StepPending, StepStatus.StepRunning, StepStatus.StepRetrying].includes(step.status));
    this.addEvent(id, "task.resumed", { from: TaskStatus.TaskPaused, to: TaskStatus.TaskRunning });
    this.publish("task.resumed", { task_id: id, status: TaskStatus.TaskRunning }, id, task.conversation_id ?? "");
    this.runSteps(id, todo, 0, this.finalContentForTask(task), 250);
    return clone(task);
  }

  // ---------------------------------------------------------------------------
  // Schedules
  // ---------------------------------------------------------------------------

  async ListSchedules(): Promise<ScheduleJob[]> {
    await delay(110);
    return clone(this.s.schedules);
  }

  async ListScheduleRuns(jobID: string, limit: number): Promise<ScheduleRun[]> {
    await delay(120);
    if (!this.s.schedules.some((item) => item.id === jobID)) throw new Error("定时任务不存在或已被删除");
    return clone(
      this.s.scheduleRuns
        .filter((item) => item.job_id === jobID)
        .sort((a, b) => b.scheduled_for - a.scheduled_for)
        .slice(0, limit > 0 ? limit : 50),
    );
  }

  async SaveSchedule(input: ScheduleInput): Promise<ScheduleJob> {
    await delay(180);
    const name = input.name.trim();
    const prompt = input.prompt.trim();
    const type = input.schedule_type;
    const timezone = input.timezone.trim() || "Local";
    const catchup = input.catchup_policy || "skip";
    if (!name) throw new Error("定时任务名称不能为空");
    if (!prompt) throw new Error("定时任务执行内容不能为空");
    if (![ScheduleType.ScheduleOnce, ScheduleType.ScheduleDaily, ScheduleType.ScheduleWeekly, ScheduleType.ScheduleInterval].includes(type)) {
      throw new Error(`不支持的调度类型 ${type}`);
    }
    if (!["all", "skip", "latest"].includes(catchup)) throw new Error(`无效的错过补执行策略 ${catchup}`);
    if (type === ScheduleType.ScheduleOnce) {
      if (!input.run_at || input.run_at <= 0) throw new Error("单次任务必须设置执行时间");
      if (input.run_at <= Date.now()) throw new Error("单次任务的执行时间必须晚于当前时间");
    } else if (type === ScheduleType.ScheduleInterval) {
      if (!input.interval_seconds || input.interval_seconds <= 0) throw new Error("固定间隔必须大于 0 秒");
    } else {
      if (!input.time_of_day || !/^([01]\d|2[0-3]):[0-5]\d$/.test(input.time_of_day)) throw new Error("时间格式应为 HH:MM");
      if (type === ScheduleType.ScheduleWeekly && (input.weekday === undefined || input.weekday < 0 || input.weekday > 6)) {
        throw new Error("星期必须在 0（周日）到 6（周六）之间");
      }
    }
    const now = Date.now();
    const existing = input.id ? this.s.schedules.find((item) => item.id === input.id) : undefined;
    if (input.id && !existing) throw new Error("定时任务不存在或已被删除");
    const timing: ScheduleTiming = {
      schedule_type: type,
      run_at: type === ScheduleType.ScheduleOnce ? input.run_at : undefined,
      time_of_day: type === ScheduleType.ScheduleDaily || type === ScheduleType.ScheduleWeekly ? input.time_of_day : undefined,
      weekday: type === ScheduleType.ScheduleWeekly ? input.weekday : undefined,
      interval_seconds: type === ScheduleType.ScheduleInterval ? input.interval_seconds : undefined,
      enabled: Boolean(input.enabled),
    };
    let nextRun = 0;
    if (timing.enabled) {
      const next = computeNextRun(timing, now);
      if (!next) throw new Error("计划没有未来执行时间");
      nextRun = next;
    }
    const job: ScheduleJob = {
      id: existing?.id ?? uid("job"),
      name,
      prompt,
      schedule_type: type,
      run_at: timing.run_at,
      time_of_day: timing.time_of_day,
      weekday: timing.weekday,
      interval_seconds: timing.interval_seconds,
      timezone,
      catchup_policy: catchup,
      enabled: Boolean(input.enabled),
      next_run_at: nextRun,
      last_run_at: existing?.last_run_at,
      created_at: existing?.created_at ?? now,
      updated_at: now,
    };
    if (existing) {
      const index = this.s.schedules.findIndex((item) => item.id === existing.id);
      this.s.schedules[index] = job;
      this.publish("schedule.updated", { job: clone(job) }, "", "");
    } else {
      this.s.schedules.unshift(job);
      this.publish("schedule.created", { job: clone(job) }, "", "");
    }
    return clone(job);
  }

  async SetScheduleEnabled(id: string, enabled: boolean): Promise<ScheduleJob> {
    await delay(140);
    const job = this.s.schedules.find((item) => item.id === id);
    if (!job) throw new Error("定时任务不存在或已被删除");
    const now = Date.now();
    let nextRun = 0;
    if (enabled) {
      const next = computeNextRun({ ...job, enabled: true }, now);
      if (!next) throw new Error("计划没有未来执行时间");
      nextRun = next;
    }
    job.enabled = enabled;
    job.next_run_at = nextRun;
    job.updated_at = now;
    this.publish("schedule.updated", { job: clone(job) }, "", "");
    return clone(job);
  }

  async DeleteSchedule(id: string): Promise<void> {
    await delay(140);
    if (!this.s.schedules.some((item) => item.id === id)) throw new Error("定时任务不存在或已被删除");
    this.s.schedules = this.s.schedules.filter((item) => item.id !== id);
    this.s.scheduleRuns = this.s.scheduleRuns.filter((item) => item.job_id !== id);
    this.publish("schedule.deleted", { job_id: id }, "", "");
  }

  async RunScheduleNow(jobID: string): Promise<ScheduleRun> {
    await delay(200);
    const job = this.s.schedules.find((item) => item.id === jobID);
    if (!job) throw new Error("定时任务不存在或已被删除");
    const now = Date.now();
    const task = this.createTaskRecord({
      title: job.name,
      description: job.prompt,
      source: `schedule:${job.id}`,
      taskType: "scheduled",
    });
    const run: ScheduleRun = {
      id: uid("run"),
      job_id: job.id,
      task_id: task.id,
      scheduled_for: now,
      status: "running",
      trigger_type: "manual",
      created_at: now,
    };
    this.s.scheduleRuns.unshift(run);
    job.last_run_at = now;
    job.updated_at = now;
    this.publish("schedule.triggered", { job_id: job.id, run: clone(run), task_id: task.id }, task.id);
    this.publish("schedule.run_updated", { run_id: run.id, status: run.status, task_id: task.id }, task.id);
    this.kickoffTask(task.id, buildScheduledReply(job.name, job.prompt), 320);
    return clone(run);
  }

  // ---------------------------------------------------------------------------
  // Memories
  // ---------------------------------------------------------------------------

  async ListMemories(filter: MemoryFilter): Promise<Memory[]> {
    await delay(130);
    const query = filter.query?.trim().toLowerCase() ?? "";
    const wantedStatus = filter.status === "all" ? "" : filter.status || "active";
    const results = this.s.memories.filter((item) => {
      if (filter.memory_type && item.memory_type !== filter.memory_type) return false;
      if (filter.scope_id && item.scope_id !== filter.scope_id) return false;
      if (wantedStatus && item.status !== wantedStatus) return false;
      if (query && !`${item.title} ${item.content} ${item.scope_id ?? ""}`.toLowerCase().includes(query)) return false;
      return true;
    });
    return clone(results.sort((a, b) => b.updated_at - a.updated_at).slice(0, filter.limit && filter.limit > 0 ? filter.limit : 100));
  }

  private validateMemoryInput(input: MemoryInput): void {
    if (!["user", "project", "task", "session", "experience"].includes(input.memory_type)) {
      throw new Error(`无效的记忆类型 ${input.memory_type}`);
    }
    if (!input.title.trim()) throw new Error("记忆标题不能为空");
    if (!input.content.trim()) throw new Error("记忆内容不能为空");
    if (input.importance < 0 || input.importance > 5) throw new Error("记忆重要性必须在 0 到 5 之间");
    if (!input.source_type.trim()) throw new Error("长期记忆必须记录来源类型");
    if ((input.valid_until ?? 0) < 0) throw new Error("有效期不能为负数");
  }

  async CreateMemory(input: MemoryInput): Promise<Memory> {
    await delay(160);
    const data = clone(input);
    this.validateMemoryInput(data);
    const now = Date.now();
    const status = (data.status || "active").trim() || "active";
    if (!["active", "archived"].includes(status)) throw new Error("记忆状态必须为 active 或 archived");
    if (data.valid_until && data.valid_until <= now) throw new Error("记忆有效期必须晚于当前时间");
    const topicKey = data.topic_key?.trim()
      || (data.memory_type === "user" ? "user.other" : data.memory_type === "experience" ? "project.experience" : data.memory_type === "project" ? "project.other" : "");
    const memory: Memory = {
      id: uid("mem"),
      memory_type: data.memory_type,
      scope_id: data.scope_id?.trim() || "",
      topic_key: topicKey,
      subject_key: data.subject_key?.trim() || "",
      title: data.title.trim(),
      content: data.content.trim(),
      source_type: data.source_type.trim(),
      source_id: data.source_id?.trim() || "",
      importance: data.importance,
      status,
      valid_until: data.valid_until,
      access_count: 0,
      created_at: now,
      updated_at: now,
    };
    this.s.memories.unshift(memory);
    this.publish("memory.created", { memory: clone(memory) }, "", "");
    return clone(memory);
  }

  async UpdateMemory(input: MemoryInput): Promise<Memory> {
    await delay(160);
    const memory = this.s.memories.find((item) => item.id === input.id);
    if (!memory) throw new Error("记忆不存在或已被删除");
    const data = clone(input);
    if (!data.title.trim()) data.title = memory.title;
    if (!data.content.trim()) data.content = memory.content;
    if (!data.memory_type) data.memory_type = memory.memory_type;
    if (!data.source_type.trim()) data.source_type = memory.source_type;
    if (!data.status) data.status = memory.status as Memory["status"];
    this.validateMemoryInput(data);
    if (!["active", "archived"].includes(data.status || "")) throw new Error("记忆状态必须为 active 或 archived");
    if (data.valid_until && data.valid_until <= Date.now()) throw new Error("记忆有效期必须晚于当前时间");
    memory.memory_type = data.memory_type;
    memory.scope_id = data.scope_id?.trim() ?? memory.scope_id;
    memory.topic_key = data.topic_key?.trim() || memory.topic_key || (memory.memory_type === "user" ? "user.other" : "project.other");
    memory.subject_key = data.subject_key?.trim() || memory.subject_key || "";
    memory.title = data.title.trim();
    memory.content = data.content.trim();
    memory.source_type = data.source_type.trim();
    if (data.source_id?.trim()) memory.source_id = data.source_id.trim();
    memory.importance = data.importance;
    memory.status = data.status || memory.status;
    memory.valid_until = data.valid_until;
    memory.updated_at = Date.now();
    this.publish("memory.updated", { memory: clone(memory) }, "", "");
    return clone(memory);
  }

  async DeleteMemory(id: string): Promise<void> {
    await delay(140);
    const memory = this.s.memories.find((item) => item.id === id);
    if (!memory) throw new Error("记忆不存在或已被删除");
    this.s.memories = this.s.memories.filter((item) => item.id !== id);
    this.publish("memory.deleted", { memory: clone(memory) }, "", "");
  }

  async GetMemoryForest(): Promise<MemoryForest> {
    await delay(110);
    const now = Date.now();
    const groups = new Map<string, { scopeType: "user" | "project"; scopeId: string; memories: Memory[] }>();
    const other: Memory[] = [];
    for (const memory of this.s.memories) {
      if (memory.memory_type === "user") {
        const key = "user:";
        const group = groups.get(key) ?? { scopeType: "user" as const, scopeId: "", memories: [] };
        group.memories.push(memory);
        groups.set(key, group);
      } else if (memory.memory_type === "project" || memory.memory_type === "experience") {
        const scopeId = memory.scope_id ?? "";
        const key = `project:${scopeId}`;
        const group = groups.get(key) ?? { scopeType: "project" as const, scopeId, memories: [] };
        group.memories.push(memory);
        groups.set(key, group);
      } else {
        other.push(memory);
      }
    }
    const treeTitle = (type: string, id: string) => type === "user" ? "用户画像" : id ? `项目画像 · ${id}` : "全局项目记忆";
    const trees: MemoryTree[] = [];
    for (const group of groups.values()) {
      const topicsMap = new Map<string, Memory[]>();
      for (const memory of group.memories) {
        const topicKey = memory.topic_key || (group.scopeType === "user" ? "user.other" : "project.other");
        topicsMap.set(topicKey, [...(topicsMap.get(topicKey) ?? []), memory]);
      }
      const topics: MemoryTopic[] = [];
      let latest = 0;
      for (const [topicKey, facts] of topicsMap.entries()) {
        const nodeId = `mock-node-topic-${group.scopeType}-${group.scopeId || "global"}-${topicKey}`;
        const override = this.memoryNodeOverrides.get(nodeId);
        const title = topicKey.split(".").slice(1).join(".") || topicKey;
        const updated = Math.max(...facts.map((item) => item.updated_at), 0);
        latest = Math.max(latest, updated);
        topics.push({
          node: {
            id: nodeId, scope_type: group.scopeType, scope_id: group.scopeId, layer: "topic", topic_key: topicKey,
            title: title === "other" ? "其他信息" : title === "stack" ? "技术栈与架构" : title === "communication" ? "沟通偏好" : title,
            summary: facts.map((item) => item.title).join("；"),
            status: override?.status ?? "active", dirty: false, pinned: override?.pinned ?? false,
            updated_at: updated, created_at: updated,
          },
          facts: [...facts].sort((a, b) => b.updated_at - a.updated_at),
        });
      }
      const rootId = `mock-node-root-${group.scopeType}-${group.scopeId || "global"}`;
      const rootOverride = this.memoryNodeOverrides.get(rootId);
      const root: MemoryNode = {
        id: rootId, scope_type: group.scopeType, scope_id: group.scopeId, layer: "root",
        title: treeTitle(group.scopeType, group.scopeId), summary: topics.map((topic) => topic.node.title).join("、"),
        status: rootOverride?.status ?? "active", dirty: false, pinned: rootOverride?.pinned ?? false,
        updated_at: latest || now, created_at: latest || now,
      };
      trees.push({ scope_type: group.scopeType, scope_id: group.scopeId, title: treeTitle(group.scopeType, group.scopeId), root, topics });
    }
    return { trees, other: clone(other) };
  }

  async UpdateMemoryNode(nodeID: string, status: string, pinned: boolean): Promise<MemoryNode> {
    await delay(100);
    this.memoryNodeOverrides.set(nodeID, { status, pinned });
    this.publish("memory.tree.updated", { node_id: nodeID, status, pinned }, "", "");
    return {
      id: nodeID, scope_type: "", layer: "", title: "", summary: "", status, dirty: false, pinned,
      updated_at: Date.now(), created_at: Date.now(),
    };
  }

  async RebuildMemoryNode(nodeID: string): Promise<void> {
    await delay(120);
    this.publish("memory.tree.updated", { node_id: nodeID, rebuilt: true }, "", "");
  }

  // ---------------------------------------------------------------------------
  // Tools
  // ---------------------------------------------------------------------------

  async ListTools(): Promise<ToolDefinition[]> {
    await delay(110);
    return clone([...this.s.tools].sort((a, b) => a.name.localeCompare(b.name)));
  }

  async SetToolEnabled(name: string, enabled: boolean): Promise<ToolDefinition[]> {
    await delay(160);
    const tool = this.s.tools.find((item) => item.name === name);
    if (!tool) throw new Error(`工具 “${name}” 不存在`);
    tool.enabled = enabled;
    this.publish("tool.updated", { tool: clone(tool) }, "", "");
    return clone([...this.s.tools].sort((a, b) => a.name.localeCompare(b.name)));
  }

  // ---------------------------------------------------------------------------
  // Models and settings
  // ---------------------------------------------------------------------------

  async ListModels(): Promise<ModelConfig[]> {
    await delay(110);
    return clone(this.s.models);
  }

  private validateModelInput(input: ModelConfigInput): void {
    if (!input.name.trim()) throw new Error("模型配置名称不能为空");
    if (!input.model.trim()) throw new Error("模型名称不能为空");
    if (input.provider && input.provider !== "openai-compatible") {
      throw new Error(`当前只支持 openai-compatible 模型提供方，不支持 “${input.provider}”`);
    }
    let parsed: URL;
    try {
      parsed = new URL(input.base_url.trim());
    } catch {
      throw new Error("Base URL 必须是合法的 http(s) 地址");
    }
    if (!["http:", "https:"].includes(parsed.protocol) || !parsed.host) throw new Error("Base URL 必须是合法的 http(s) 地址");
    if (input.temperature < 0 || input.temperature > 2) throw new Error("temperature 必须在 0 到 2 之间");
    if (input.max_tokens < 16 || input.max_tokens > 200000) throw new Error("max tokens 必须在 16 到 200000 之间");
  }

  async SaveModel(input: ModelConfigInput): Promise<ModelConfig> {
    await delay(190);
    const data = clone(input);
    this.validateModelInput(data);
    const now = Date.now();
    const existing = data.id ? this.s.models.find((item) => item.id === data.id) : undefined;
    if (data.id && !existing) throw new Error("模型配置不存在或已被删除");
    const id = existing?.id ?? uid("model");
    const hasKey = data.api_key?.trim() ? true : data.clear_api_key ? false : existing?.has_api_key ?? false;
    const nextDefault = existing
      ? Boolean(data.is_default || existing.is_default)
      : Boolean(data.is_default || this.s.models.length === 0);
    const model: ModelConfig = {
      id,
      name: data.name.trim(),
      provider: data.provider || "openai-compatible",
      base_url: data.base_url.trim(),
      model: data.model.trim(),
      api_key_ref: hasKey ? id : "",
      has_api_key: hasKey,
      is_default: nextDefault,
      supports_tools: Boolean(data.supports_tools),
      temperature: data.temperature,
      max_tokens: data.max_tokens || 2048,
      created_at: existing?.created_at ?? now,
      updated_at: now,
    };
    if (nextDefault) {
      for (const item of this.s.models) {
        if (item.id !== id) {
          item.is_default = false;
          item.updated_at = now;
        }
      }
    }
    if (existing) {
      const index = this.s.models.findIndex((item) => item.id === id);
      this.s.models[index] = model;
    } else {
      this.s.models.push(model);
    }
    this.publish(existing ? "model.updated" : "model.created", { model: clone(model) }, "", "");
    return clone(model);
  }

  async DeleteModel(id: string): Promise<void> {
    await delay(160);
    const existing = this.s.models.find((item) => item.id === id);
    if (!existing) throw new Error("模型配置不存在或已被删除");
    this.s.models = this.s.models.filter((item) => item.id !== id);
    if (existing.is_default && this.s.models.length > 0) {
      this.s.models[0].is_default = true;
      this.s.models[0].updated_at = Date.now();
    }
    this.publish("model.deleted", { model_id: id }, "", "");
  }

  async SetDefaultModel(id: string): Promise<ModelConfig> {
    await delay(160);
    const target = this.s.models.find((item) => item.id === id);
    if (!target) throw new Error("模型配置不存在或已被删除");
    const now = Date.now();
    for (const model of this.s.models) {
      model.is_default = model.id === id;
      model.updated_at = now;
    }
    this.publish("model.updated", { model: clone(target) }, "", "");
    return clone(target);
  }

  async TestModel(id: string): Promise<string> {
    await delay(850);
    const cfg = this.s.models.find((item) => item.id === id);
    if (!cfg) throw new Error("模型配置不存在或已被删除");
    const localEndpoint = /localhost|127\.0\.0\.1|\[::1\]/i.test(cfg.base_url);
    if (!cfg.has_api_key && !localEndpoint) {
      throw new Error("测试连接失败：尚未配置 API Key，请先编辑模型配置。");
    }
    if (/invalid|unauthorized/i.test(cfg.base_url)) {
      throw new Error("测试连接失败：服务返回 401 Unauthorized，请检查 API Key 与访问权限。");
    }
    return `连接成功。回复：你好，我是 ${cfg.name}，YOUYOU 的模型通道已就绪。`;
  }

  async GetSettings(): Promise<AppSettings> {
    await delay(90);
    return clone(this.s.settings);
  }

  async DetectLocalProxies(): Promise<Array<{ url: string; label: string; source: string; scheme: string }>> {
    await delay(120);
    return [
      { url: "http://127.0.0.1:7897", label: "Clash Verge Rev (HTTP)", source: "port", scheme: "http" },
      { url: "http://127.0.0.1:10809", label: "v2rayN (HTTP)", source: "port", scheme: "http" },
    ];
  }

  private validateSettings(input: AppSettings): AppSettings {
    const next = clone(input);
    const originalWorkspaceRoot = this.s.settings.workspace_root;
    next.workspace_root = originalWorkspaceRoot;
    const seen = new Set<string>();
    const directories: string[] = [];
    const addDirectory = (raw: string) => {
      const value = raw.trim().replace(/[\\/]+$/, (match) => (match.length > 1 ? match : match));
      if (!value || seen.has(value.toLowerCase())) return;
      seen.add(value.toLowerCase());
      directories.push(value);
    };
    for (const raw of next.allowed_directories ?? []) addDirectory(raw);
    if (directories.length > 20) throw new Error("授权目录数量不能超过 20 个");
    next.allowed_directories = directories;
    if (next.max_concurrent_tasks < 1 || next.max_concurrent_tasks > 8) throw new Error("并发任务数必须在 1 到 8 之间");
    if (next.max_task_steps < 1 || next.max_task_steps > 50) throw new Error("最大步骤数必须在 1 到 50 之间");
    const proxy = (next.http_proxy ?? "").trim();
    if (proxy) {
      let parsed: URL;
      try {
        parsed = new URL(proxy);
      } catch {
        throw new Error(`代理地址无效: “${proxy}”`);
      }
      if (!["http:", "https:", "socks5:", "socks5h:"].includes(parsed.protocol) || !parsed.hostname) {
        throw new Error("代理协议仅支持 http、https、socks5、socks5h");
      }
      next.http_proxy = parsed.toString();
    } else {
      next.http_proxy = "";
    }
    next.no_proxy = (next.no_proxy ?? "").trim();
    if (!["dark", "light"].includes(next.theme)) throw new Error("主题必须为 dark 或 light");
    if (!["sensevoice", "command", "disabled"].includes(next.asr_provider)) {
      throw new Error(`不支持的 ASR provider “${next.asr_provider}”`);
    }
    next.asr_args = (next.asr_args ?? []).map((item) => item.trim()).filter(Boolean);
    next.asr_timeout_seconds = Number(next.asr_timeout_seconds) || 120;
    if (next.asr_timeout_seconds < 5 || next.asr_timeout_seconds > 1800) throw new Error("ASR 超时必须在 5 到 1800 秒之间");
    if (next.asr_provider === "command") {
      if (!next.asr_command.trim()) throw new Error("command ASR 模式必须配置本地命令");
      if (!next.asr_args.some((arg) => arg.includes("{audio}"))) {
        throw new Error("command ASR 的参数中必须包含 {audio} 占位符");
      }
    }
    return next;
  }

  async SaveSettings(input: AppSettings): Promise<AppSettings> {
    await delay(230);
    this.s.settings = this.validateSettings(input);
    this.s.voiceStatus.mode = this.s.settings.asr_provider as VoiceStatus["mode"];
    this.computedHealth();
    this.publish("settings.updated", { settings: clone(this.s.settings) }, "", "");
    return clone(this.s.settings);
  }

  async Workspace(): Promise<string> {
    await delay(60);
    return this.s.settings.workspace_root;
  }

  // ---------------------------------------------------------------------------
  // Voice resources and transcription
  // ---------------------------------------------------------------------------

  async VoiceStatus(): Promise<VoiceStatus> {
    await delay(100);
    return clone({ ...this.s.voiceStatus, mode: this.s.settings.asr_provider as VoiceStatus["mode"] });
  }

  async PrepareVoice(): Promise<boolean> {
    await delay(160);
    if (this.voicePreparing) return false;
    this.voicePreparing = true;
    for (const handle of this.voiceTimers) clearTimeout(handle);
    this.voiceTimers = [];
    const modelTotal = 1_047_306_412;
    const runtimeTotal = 64_880_640;
    const total = modelTotal + runtimeTotal;
    for (let index = 1; index <= 5; index += 1) {
      this.voiceTimers.push(
        setTimeout(() => {
          this.publish("voice.progress", {
            progress: {
              kind: index <= 2 ? "runtime" : "model",
              label: index <= 2 ? "正在准备语音运行库" : "正在下载并校验 SenseVoice 模型",
              current: Math.round((total * index) / 5),
              total,
            },
          });
        }, index * 320),
      );
    }
    this.voiceTimers.push(
      setTimeout(() => {
        this.voicePreparing = false;
        this.s.voiceStatus = {
          ...this.s.voiceStatus,
          mode: this.s.settings.asr_provider as VoiceStatus["mode"],
          model_ready: true,
          runtime_ready: true,
          model_bytes: modelTotal,
          runtime_bytes: runtimeTotal,
          bytes: total,
        };
        this.computedHealth();
        this.publish("voice.assets", { status: clone(this.s.voiceStatus) });
      }, 1880),
    );
    return true;
  }

  async TranscribeAudio(audioBase64: string): Promise<string> {
    await delay(760);
    if (!audioBase64 || typeof audioBase64 !== "string") throw new Error("录音数据为空");
    try {
      const head = atob(audioBase64.slice(0, 32));
      if (head.slice(0, 4) !== "RIFF" || head.slice(8, 12) !== "WAVE") {
        throw new Error("format");
      }
    } catch {
      throw new Error("无法解析录音数据，请重新录制一段 WAV 音频。");
    }
    const replies = [
      "请帮我把本周的会议记录整理成三条行动项，并标出还需要我确认的负责人。",
      "检查发布前还缺少哪些工作，先列一份只读检查清单，不要修改文件。",
      "把今天讨论的想法整理成一份简洁的项目周报，重点写下风险和下一步。",
    ];
    const reply = replies[this.transcribeCount % replies.length];
    this.transcribeCount += 1;
    return reply;
  }

  // ---------------------------------------------------------------------------
  // Notifications and devices
  // ---------------------------------------------------------------------------

  async ListNotifications(limit: number): Promise<Notification[]> {
    await delay(90);
    return clone([...this.s.notifications].sort((a, b) => b.created_at - a.created_at).slice(0, limit > 0 ? limit : 100));
  }

  async MarkNotificationRead(id: string): Promise<void> {
    await delay(80);
    const notification = this.s.notifications.find((item) => item.id === id);
    if (!notification) throw new Error("通知不存在或已被删除");
    notification.read = true;
    this.publish("notification.updated", { notification: clone(notification) }, notification.task_id ?? "");
  }

  async ListDevices(): Promise<Device[]> {
    await delay(80);
    return clone(this.s.devices);
  }

  // ---------------------------------------------------------------------------
  // Computer Use (mock state)
  // ---------------------------------------------------------------------------

  private cuaEstop: { active: boolean; reason?: string; updated_at?: string } = { active: false };
  private cuaGrants: Array<{
    scope: string;
    task_id: string;
    process_name: string;
    process_path?: string;
    window_title?: string;
    granted_at: string;
  }> = [];

  async GetCUAStatus(): Promise<{
    enabled: boolean;
    mode: CUAPermissionMode;
    emergency_stop: { active: boolean; reason?: string; updated_at?: string };
    grants: Array<{
      scope: string;
      task_id: string;
      process_name: string;
      process_path?: string;
      window_title?: string;
      granted_at: string;
    }>;
    browser_grants: Array<{
      scope: string;
      task_id: string;
      endpoint?: string;
      url?: string;
      granted_at: string;
    }>;
  }> {
    await delay(60);
    const enabled = this.s.tools.some((item) => item.name === "computer.list_windows" && item.enabled);
    return {
      enabled,
      mode: this.s.settings.cua_permission_mode || CUAPermissionMode.CUAPermissionConversation,
      emergency_stop: { ...this.cuaEstop },
      grants: this.cuaGrants.map((g) => ({ ...g })),
      browser_grants: [],
    };
  }

  async SetCUAEmergencyStop(active: boolean, reason: string): Promise<{ active: boolean; reason?: string; updated_at?: string }> {
    await delay(60);
    this.cuaEstop = { active, reason: reason.trim() || undefined, updated_at: new Date().toISOString() };
    this.publish("cua.estop", { active: this.cuaEstop.active, reason: this.cuaEstop.reason });
    return { ...this.cuaEstop };
  }

  async GrantCUAApp(
    taskID: string,
    target: { process_name: string; process_path?: string; window_title?: string },
  ): Promise<{
    scope: string;
    task_id: string;
    process_name: string;
    process_path?: string;
    window_title?: string;
    granted_at: string;
  }> {
    await delay(60);
    const appKey = (target.process_path || target.process_name || "unknown").toLowerCase();
    const scope = `task:${taskID}|app:${appKey}`;
    const grant = {
      scope,
      task_id: taskID,
      process_name: target.process_name.toLowerCase(),
      process_path: target.process_path,
      window_title: target.window_title,
      granted_at: new Date().toISOString(),
    };
    this.cuaGrants = [...this.cuaGrants.filter((g) => g.scope !== scope), grant];
    this.publish("cua.grant", { scope, process_name: grant.process_name }, taskID);
    return { ...grant };
  }

  async RevokeCUAGrant(taskID: string, scope: string): Promise<boolean> {
    await delay(60);
    const before = this.cuaGrants.length;
    this.cuaGrants = this.cuaGrants.filter((g) => !(g.task_id === taskID && g.scope === scope));
    const removed = this.cuaGrants.length < before;
    if (removed) this.publish("cua.grant.revoked", { scope }, taskID);
    return removed;
  }
}
