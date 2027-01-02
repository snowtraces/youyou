import { useEffect, useMemo, useRef } from "react";
import { LoaderCircle } from "lucide-react";
import { TERMINAL_TASK_STATUSES, type Task, type TaskDetail } from "../api/types";
import { formatClock, prettyJson } from "../lib/format";
import { eventToActivity, stepActivityEvents, type LiveActivity } from "../lib/taskProgress";

function hasDisplayValue(value: unknown): boolean {
  if (value === undefined || value === null || value === "") return false;
  if (typeof value === "object" && !Array.isArray(value)) {
    return Object.keys(value as Record<string, unknown>).length > 0;
  }
  return true;
}

function formatDetailValue(value: unknown): string {
  if (typeof value === "string") return value;
  return prettyJson(value);
}

/**
 * Ephemeral live view shown in the chat stream ONLY while a task is running.
 * Displays the current step's thinking/activity log, input, and output in a
 * scrollable viewport, and disappears automatically once the task terminates.
 */
export function ChatTaskActivity({
  task,
  detail,
}: {
  task: Task;
  detail: TaskDetail | null;
}) {
  const effectiveTask = detail?.task.id === task.id ? detail.task : task;
  const terminal = TERMINAL_TASK_STATUSES.has(effectiveTask.status);
  const steps = detail?.task.id === task.id ? (detail.steps ?? []) : [];
  const events = detail?.task.id === task.id ? (detail.events ?? []) : [];

  const currentStep =
    steps.find((step) => step.id === effectiveTask.current_step_id) ??
    steps.find((step) => step.status === "RUNNING" || step.status === "RETRYING" || step.status === "WAITING_APPROVAL");

  const activities = useMemo(() => {
    if (currentStep) {
      const scoped = stepActivityEvents(events, currentStep.id);
      if (scoped.length > 0) return scoped;
    }
    const fallback: LiveActivity[] = [];
    for (const event of events) {
      const item = eventToActivity(event);
      if (item) fallback.push(item);
    }
    return fallback.slice(-20);
  }, [events, currentStep]);

  const inputText = useMemo(
    () => (currentStep && hasDisplayValue(currentStep.input) ? formatDetailValue(currentStep.input) : ""),
    [currentStep],
  );
  const outputText = useMemo(
    () => (currentStep && hasDisplayValue(currentStep.output) ? formatDetailValue(currentStep.output) : ""),
    [currentStep],
  );

  const scrollerRef = useRef<HTMLDivElement>(null);
  const prevStepIdRef = useRef<string | undefined>(undefined);
  const stickBottomRef = useRef(true);

  const scrollSignature = `${currentStep?.id ?? ""}|${activities.length}|${inputText.length}|${outputText.length}`;

  useEffect(() => {
    const el = scrollerRef.current;
    if (!el) return;
    const stepChanged = prevStepIdRef.current !== currentStep?.id;
    prevStepIdRef.current = currentStep?.id;
    if (stepChanged) {
      stickBottomRef.current = true;
      el.scrollTop = 0;
      return;
    }
    if (stickBottomRef.current) {
      el.scrollTop = el.scrollHeight;
    }
  }, [scrollSignature, currentStep?.id]);

  if (terminal) return null;

  const headerTitle = currentStep
    ? `步骤 ${String(currentStep.sequence).padStart(2, "0")} · ${currentStep.title}`
    : effectiveTask.status === "PLANNING"
      ? "正在规划执行步骤"
      : effectiveTask.status === "PAUSED"
        ? "已暂停"
        : effectiveTask.status === "WAITING_APPROVAL"
          ? "等待审批"
          : effectiveTask.status === "WAITING_INPUT"
            ? "等待输入"
            : "准备执行";

  const showSpinner =
    effectiveTask.status === "PLANNING" ||
    effectiveTask.status === "RUNNING" ||
    effectiveTask.status === "RETRYING" ||
    effectiveTask.status === "PENDING";

  return (
    <section
      className={showSpinner ? "chat-live-step is-active" : "chat-live-step"}
      aria-label="当前步骤实时明细"
      aria-live="polite"
    >
      <header className="chat-live-step__head">
        {showSpinner && <LoaderCircle size={13} className="icon spin chat-live-step__spinner" aria-hidden="true" />}
        <span className="chat-live-step__title" title={headerTitle}>{headerTitle}</span>
        {currentStep && (
          <code className="chat-live-step__tool">{currentStep.tool_name || "模型推理"}</code>
        )}
      </header>

      <div
        className="chat-live-step__scroll"
        ref={scrollerRef}
        onScroll={(event) => {
          const el = event.currentTarget;
          stickBottomRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 28;
        }}
      >
        <div className="chat-live-step__block">
          <span className="chat-live-step__label">思考 / 动态</span>
          {activities.length > 0 ? (
            <ul className="chat-live-step__thoughts">
              {activities.map((item) => (
                <li key={item.id}>
                  <span className="chat-live-step__time">{formatClock(item.timestamp)}</span>
                  <span className="chat-live-step__msg">
                    {item.message}
                    {item.detail && <small>{item.detail}</small>}
                  </span>
                </li>
              ))}
            </ul>
          ) : (
            <p className="chat-live-step__empty">
              {effectiveTask.status === "PLANNING"
                ? "正在分析需求并生成执行计划"
                : effectiveTask.status === "WAITING_APPROVAL"
                  ? "等待你在右侧任务巡检中处理审批"
                  : "正在执行当前步骤"}
              {showSpinner ? (
                <span className="thinking-dots" aria-hidden="true">
                  <span>.</span><span>.</span><span>.</span>
                </span>
              ) : (
                "…"
              )}
            </p>
          )}
        </div>

        {inputText && (
          <div className="chat-live-step__block">
            <span className="chat-live-step__label">输入</span>
            <pre className="chat-live-step__pre">{inputText}</pre>
          </div>
        )}

        {outputText && (
          <div className="chat-live-step__block">
            <span className="chat-live-step__label">输出</span>
            <pre className="chat-live-step__pre">{outputText}</pre>
          </div>
        )}
      </div>
    </section>
  );
}
