import { useEffect, useState, type ComponentType } from "react";
import {
  AlertTriangle,
  ArrowUpRight,
  ChevronDown,
  Clock,
  ExternalLink,
  File as FileIcon,
  FileArchive,
  FileAudio,
  FileCode2,
  FileImage,
  FileSpreadsheet,
  FileText,
  FileVideo,
  FolderOpen,
  ListChecks,
  Pause,
  Play,
  Presentation,
  RefreshCw,
  XCircle,
} from "lucide-react";
import {
  TERMINAL_TASK_STATUSES,
  type TaskDetail,
  type TaskEvent,
  type TaskStep,
  type ToolExecution,
} from "../api/types";
import {
  cx,
  errorMessage,
  formatAgo,
  formatDuration,
  formatDurationMs,
  formatFullTime,
  formatTokenCount,
  formatTokens,
  prettyJson,
  stepStatusMeta,
  taskStatusMeta,
} from "../lib/format";
import { useAppStore } from "../store/AppStore";
import { ApprovalCard } from "./ApprovalCard";
import { MarkdownRenderer } from "./MarkdownView";
import { Badge, Button, Disclosure, EmptyState, InlineNotice, RiskBadge, SkeletonRows } from "./ui";

type TaskAction = "cancel" | "pause" | "resume";

export function TaskDetailView({
  variant = "full",
  onOpenFull,
}: {
  variant?: "full" | "inspector";
  onOpenFull?: () => void;
}) {
  const {
    api,
    selectedTaskId,
    taskDetail,
    taskError,
    refreshDashboard,
    refreshTaskDetail,
    toast,
  } = useAppStore();
  const [actionBusy, setActionBusy] = useState<TaskAction | "refresh" | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [fileAction, setFileAction] = useState<{ path: string; reveal: boolean } | null>(null);
  const [expandedInspectorStepId, setExpandedInspectorStepId] = useState<string | null>(null);
  const [nowTick, setNowTick] = useState(() => Date.now());

  const detail: TaskDetail | null =
    taskDetail && taskDetail.task.id === selectedTaskId ? taskDetail : null;
  const inspector = variant === "inspector";

  useEffect(() => {
    setExpandedInspectorStepId(null);
  }, [selectedTaskId]);

  const hasRunningStep = Boolean(
    detail &&
      !TERMINAL_TASK_STATUSES.has(detail.task.status) &&
      (detail.steps ?? []).some(
        (step) => (step.status === "RUNNING" || step.status === "RETRYING") && Boolean(step.started_at),
      ),
  );

  useEffect(() => {
    if (!hasRunningStep) return;
    setNowTick(Date.now());
    const timer = window.setInterval(() => setNowTick(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [hasRunningStep]);

  const runAction = async (action: TaskAction) => {
    if (!detail) return;
    setActionBusy(action);
    setActionError(null);
    try {
      const taskId = detail.task.id;
      if (action === "cancel") await api.CancelTask(taskId);
      if (action === "pause") await api.PauseTask(taskId);
      if (action === "resume") await api.ResumeTask(taskId);
      toast(
        "success",
        action === "cancel" ? "任务已取消" : action === "pause" ? "任务已暂停" : "任务已继续执行",
      );
      await Promise.all([refreshDashboard(true), refreshTaskDetail(taskId, true)]);
    } catch (caught) {
      const message = errorMessage(caught);
      setActionError(message);
      toast("error", message);
    } finally {
      setActionBusy(null);
    }
  };

  const refreshDetail = async () => {
    if (!detail) return;
    setActionBusy("refresh");
    setActionError(null);
    try {
      await refreshTaskDetail(detail.task.id, false);
    } catch (caught) {
      setActionError(errorMessage(caught));
    } finally {
      setActionBusy(null);
    }
  };

  const openGeneratedFile = async (path: string, reveal: boolean) => {
    if (!detail) return;
    setFileAction({ path, reveal });
    setActionError(null);
    try {
      await api.OpenTaskGeneratedFile(detail.task.id, path, reveal);
    } catch (caught) {
      const message = errorMessage(caught);
      setActionError(message);
      toast("error", message);
    } finally {
      setFileAction(null);
    }
  };

  if (!selectedTaskId) {
    return <EmptyState icon={ListChecks} title="暂无任务" compact={inspector} />;
  }

  if (!detail && !taskError) {
    return (
      <div className="task-detail-skeleton" aria-busy="true" aria-label="正在加载任务详情">
        <SkeletonRows count={3} />
        <div className="skeleton skeleton--block" />
        <SkeletonRows count={2} />
      </div>
    );
  }

  if (!detail) {
    return (
      <EmptyState
        icon={AlertTriangle}
        title="加载失败"
        description={taskError ?? "任务不存在或已被删除。"}
        compact={inspector}
        action={
          <Button
            size="sm"
            icon={<RefreshCw size={14} />}
            onClick={() => void refreshTaskDetail(selectedTaskId, false)}
          >
            重新加载
          </Button>
        }
      />
    );
  }

  const { task } = detail;
  const steps = detail.steps ?? [];
  const events = detail.events ?? [];
  const approvals = detail.approvals ?? [];
  const executions = detail.executions ?? [];
  const pendingApprovals = approvals.filter((item) => item.status === "pending");
  const resolvedApprovals = approvals.filter((item) => item.status !== "pending");
  const currentStep =
    steps.find((step) => step.id === task.current_step_id) ??
    steps.find((step) => step.status === "RUNNING" || step.status === "WAITING_APPROVAL");
  const currentExecution = executions.find((item) => item.step_id === currentStep?.id);
  const maxRisk = Math.max(
    0,
    ...steps.map((step) => Number(step.risk_level) || 0),
    ...approvals.map((item) => Number(item.risk_level) || 0),
  );
  const processed = steps.filter((step) => step.status === "COMPLETED" || step.status === "SKIPPED").length;
  const statusMeta = taskStatusMeta(task.status);
  const StatusIcon = statusMeta.icon;
  const terminal = TERMINAL_TASK_STATUSES.has(task.status);
  const rawPercent =
    task.status === "COMPLETED"
      ? 100
      : steps.length > 0
        ? Math.round((processed / steps.length) * 100)
        : task.status === "FAILED" || task.status === "CANCELLED"
          ? 100
          : 0;
  // Never display 100% while the task is still active (e.g. planning follow-up steps or finalizing).
  const percent = !terminal && rawPercent >= 100 ? 95 : rawPercent;
  const canCancel = !terminal;
  const canPause = task.status === "RUNNING" || task.status === "RETRYING";
  const canResume = task.status === "PAUSED" || task.status === "WAITING_INPUT";
  const currentTool = currentStep?.tool_name || (currentStep ? "模型推理" : "—");
  const currentStepTitle =
    currentStep?.title ??
    (task.status === "COMPLETED" ? "全部步骤已完成" : terminal ? statusMeta.label : "尚未开始执行");
  const progressLabel =
    steps.length > 0
      ? `${processed}/${steps.length} 步 · ${percent}%`
      : terminal
        ? statusMeta.label
        : "尚未开始";
  const elapsedSeconds = task.started_at
    ? Math.max(1, Math.round(((task.completed_at ?? Date.now()) - task.started_at) / 1000))
    : 0;
  const stepDurations = new Map<string, number>();
  let totalStepDurationMs = 0;
  for (const step of steps) {
    const ms = resolveStepDurationMs(step, events, terminal ? undefined : nowTick);
    if (ms !== undefined) {
      stepDurations.set(step.id, ms);
      totalStepDurationMs += ms;
    }
  }
  const usageSummary = summarizeTaskUsage(events);
  const usageTooltip = usageSummary
    ? `输入 ${formatTokenCount(usageSummary.promptTokens)} / 输出 ${formatTokenCount(usageSummary.completionTokens)} / 合计 ${formatTokenCount(usageSummary.totalTokens)}（${usageSummary.calls} 次调用）`
    : undefined;
  const errorText = task.error_message || task.result?.error;
  const liveActivity = latestLiveActivity(events);
  const generatedFiles = detail.generated_files ?? Array.from(
    new Set(executions.map(executionWrittenPath).filter((path): path is string => Boolean(path))),
  );

  const actionButtons = (
    <>
      {canResume && (
        <Button
          variant="primary"
          size="sm"
          icon={<Play size={14} />}
          loading={actionBusy === "resume"}
          disabled={actionBusy !== null}
          onClick={() => void runAction("resume")}
        >
          继续执行
        </Button>
      )}
      {canPause && (
        <Button
          size="sm"
          icon={<Pause size={14} />}
          loading={actionBusy === "pause"}
          disabled={actionBusy !== null}
          onClick={() => void runAction("pause")}
        >
          暂停
        </Button>
      )}
      {canCancel && (
        <Button
          variant="ghost"
          size="sm"
          className="btn-danger-text"
          icon={<XCircle size={14} />}
          loading={actionBusy === "cancel"}
          disabled={actionBusy !== null}
          onClick={() => void runAction("cancel")}
        >
          取消任务
        </Button>
      )}
    </>
  );

  const header = (
    <header className="task-head">
      <div className="task-head__toolbar">
        <div className="task-head__meta">
          <Badge tone={statusMeta.tone} icon={StatusIcon}>
            {statusMeta.label}
          </Badge>
          {!inspector && <span className="task-code">#{task.id}</span>}
        </div>
        {inspector ? (
          <button
            type="button"
            className="icon-btn icon-btn--small task-refresh"
            aria-label="刷新任务详情"
            title="刷新"
            disabled={actionBusy !== null}
            onClick={() => void refreshDetail()}
          >
            <RefreshCw size={14} className={actionBusy === "refresh" ? "spin" : ""} aria-hidden="true" />
          </button>
        ) : (
          <div className="task-actions">
            {actionButtons}
            <Button
              variant="ghost"
              size="sm"
              className="task-refresh"
              icon={<RefreshCw size={14} />}
              aria-label="刷新任务详情"
              loading={actionBusy === "refresh"}
              disabled={actionBusy !== null}
              onClick={() => void refreshDetail()}
            >
              刷新
            </Button>
          </div>
        )}
      </div>
      <h2>{task.title}</h2>
      {inspector ? (
        <div className="task-head__sub">
          {elapsedSeconds > 0 && <span>耗时 {formatDuration(elapsedSeconds)}</span>}
          {usageSummary && (
            <span className="task-head__tokens" title={usageTooltip}>
              Token {formatTokens(usageSummary.totalTokens)}
            </span>
          )}
          <span>更新于 {formatAgo(task.updated_at)}</span>
        </div>
      ) : (
        <>
          {task.description.trim() !== task.title.trim() && (
            <p className="task-description">{task.description}</p>
          )}
          <div className="task-head__sub">
            <span>
              <Clock size={13} aria-hidden="true" /> 创建于 {formatFullTime(task.created_at)}
            </span>
            <span>更新于 {formatAgo(task.updated_at)}</span>
            {elapsedSeconds > 0 && <span>耗时 {formatDuration(elapsedSeconds)}</span>}
            {usageSummary && (
              <span className="task-head__tokens" title={usageTooltip}>
                Token {formatTokens(usageSummary.totalTokens)}
              </span>
            )}
            {task.workspace && (
              <span className="task-workspace" title={`任务工作区：${task.workspace}`}>
                <FolderOpen size={13} aria-hidden="true" />
                <code>{task.workspace}</code>
              </span>
            )}
          </div>
          {terminal && errorText && (
            <p className="step-error" role="note">{errorText}</p>
          )}
        </>
      )}
      {actionError && (
        <InlineNotice tone="danger" title="操作未完成">
          {actionError}
        </InlineNotice>
      )}
    </header>
  );

  if (inspector) {
    return (
      <div className="task-detail task-detail--inspector">
        {header}

        <GeneratedFilesSection
          taskId={task.id}
          files={generatedFiles}
          fileAction={fileAction}
          onOpen={(path, reveal) => void openGeneratedFile(path, reveal)}
        />

        <section className="task-inspector-summary" aria-label="任务执行概览">
          <div className="task-inspector-progress">
            <div className="task-progress__label">
              <span>执行进度</span>
              <strong>{progressLabel}</strong>
            </div>
            <div
              className="progress-track"
              role="progressbar"
              aria-label="任务执行进度"
              aria-valuemin={0}
              aria-valuemax={100}
              aria-valuenow={percent}
            >
              <span style={{ width: `${Math.max(0, Math.min(100, percent))}%` }} />
            </div>
          </div>

          {steps.length > 0 ? (
            <div className="task-inspector-steps" role="group" aria-label="执行步骤">
              <div className="task-inspector-steps__head">
                <span className="detail-label">执行步骤</span>
                <span className="task-inspector-steps__count">
                  {steps.length} 步
                  {totalStepDurationMs > 0 ? ` · 共 ${formatDurationMs(totalStepDurationMs)}` : ""}
                </span>
              </div>
              <ol className="inspector-steps">
                {steps.map((step) => {
                  const meta = stepStatusMeta(step.status);
                  const StepIcon = meta.icon;
                  const isCurrent = step.id === currentStep?.id;
                  const expanded = expandedInspectorStepId === step.id;
                  const detailId = `inspector-step-${task.id}-${step.id}`;
                  const stepFailures = events.filter(
                    (event) =>
                      event.type === "task.step.failed" &&
                      event.payload?.step_id === step.id,
                  );
                  const stepLiveEvents = stepActivityEvents(events, step.id);
                  const stepLatest = stepLiveEvents[stepLiveEvents.length - 1];
                  const showStepLatest =
                    Boolean(stepLatest) &&
                    !terminal &&
                    (step.status === "RUNNING" || step.status === "RETRYING" || isCurrent);
                  const attemptCount = Math.max(
                    step.attempt || 0,
                    isCurrent && currentExecution ? currentExecution.attempt || 0 : 0,
                  );
                  const durationMs = stepDurations.get(step.id);
                  return (
                    <li
                      key={step.id}
                      className={cx(
                        "inspector-step",
                        isCurrent && "is-current",
                        meta.tone === "danger" && "has-error",
                      )}
                      aria-current={isCurrent ? "step" : undefined}
                    >
                      <button
                        type="button"
                        className="inspector-step__row"
                        aria-expanded={expanded}
                        aria-controls={detailId}
                        onClick={() =>
                          setExpandedInspectorStepId((current) => (current === step.id ? null : step.id))
                        }
                      >
                        <span
                          className={cx("inspector-step__node", "step-marker", `step-marker--${meta.tone}`)}
                          aria-hidden="true"
                        >
                          <StepIcon size={14} className={meta.spin ? "spin" : ""} />
                        </span>
                        <span className="inspector-step__summary">
                          <span className="inspector-step__title" title={step.title}>
                            <span className="inspector-step__seq">{String(step.sequence).padStart(2, "0")}</span>
                            {step.title}
                          </span>
                          <span className="inspector-step__meta">
                            <code>{step.tool_name || "模型推理"}</code>
                            {step.status === "COMPLETED" ? (
                              <span className="sr-only">已完成</span>
                            ) : (
                              <span className={cx("inspector-step__state", `tone-${meta.tone}`)}>{meta.label}</span>
                            )}
                            {attemptCount > 1 && (
                              <span>第 {attemptCount} 次尝试</span>
                            )}
                            {durationMs !== undefined && (
                              <span
                                className={cx(
                                  "step-duration",
                                  (step.status === "RUNNING" || step.status === "RETRYING") && "is-live",
                                )}
                                title={`步骤耗时 ${formatDurationMs(durationMs)}`}
                              >
                                {formatDurationMs(durationMs)}
                              </span>
                            )}
                          </span>
                          {showStepLatest && stepLatest && (
                            <span className="inspector-step__live" title={stepLatest.detail || stepLatest.message}>
                              {stepLatest.message}
                            </span>
                          )}
                        </span>
                        <ChevronDown size={13} className="inspector-step__chevron" aria-hidden="true" />
                      </button>
                      <div id={detailId} className="inspector-step__details" hidden={!expanded}>
                        <StepDetailContent
                          step={step}
                          failures={stepFailures}
                          activities={stepLiveEvents}
                          durationMs={durationMs}
                        />
                      </div>
                    </li>
                  );
                })}
              </ol>
              {!terminal && liveActivity && !liveActivity.stepId && (
                <div className="inspector-live-stage" role="status" aria-live="polite">
                  <RefreshCw size={12} className="spin" aria-hidden="true" />
                  <span title={liveActivity.detail || liveActivity.message}>{liveActivity.message}</span>
                </div>
              )}
            </div>
          ) : (
            <div className="task-inspector-current">
              <span className="detail-label">当前阶段</span>
              <strong>{liveActivity?.message || currentStepTitle}</strong>
              {liveActivity?.detail && (
                <span className="task-inspector-current__detail" title={liveActivity.detail}>
                  {liveActivity.detail}
                </span>
              )}
            </div>
          )}

          {usageSummary && <TokenUsageSummary usage={usageSummary} compact />}

          {errorText && (
            <p className="step-error task-inspector-error" role="note">{errorText}</p>
          )}

          {(canResume || canPause || canCancel) && (
            <div className="task-actions">{actionButtons}</div>
          )}
        </section>

        {pendingApprovals.length > 0 && (
          <section className="task-section task-section--approval" aria-labelledby={`approval-title-${task.id}`}>
            <div className="section-heading">
              <h3 id={`approval-title-${task.id}`}>待审批</h3>
              <span className="section-count">{pendingApprovals.length} 项</span>
            </div>
            <div className="approval-list">
              {pendingApprovals.map((approval) => (
                <ApprovalCard key={approval.id} approval={approval} compact />
              ))}
            </div>
          </section>
        )}

        {onOpenFull && (
          <button type="button" className="task-open-full task-open-full--footer" onClick={onOpenFull}>
            查看完整任务
            <ArrowUpRight size={14} aria-hidden="true" />
          </button>
        )}
      </div>
    );
  }

  return (
    <div className="task-detail task-detail--full">
      {header}

      <GeneratedFilesSection
        taskId={task.id}
        files={generatedFiles}
        fileAction={fileAction}
        onOpen={(path, reveal) => void openGeneratedFile(path, reveal)}
      />

      <section className="task-overview" aria-label="任务执行概览">
        <div className="task-progress">
          <div className="task-progress__label">
            <span>执行进度</span>
            <strong>{progressLabel}</strong>
          </div>
          <div
            className="progress-track"
            role="progressbar"
            aria-label="任务执行进度"
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={percent}
          >
            <span style={{ width: `${Math.max(0, Math.min(100, percent))}%` }} />
          </div>
          <div className="task-current">
            <div>
              <span className="detail-label">当前步骤</span>
              <strong>{currentStepTitle}</strong>
            </div>
            <div className="task-current__tool">
              <span className="detail-label">当前工具</span>
              <span className="tool-inline">
                <code>{currentTool}</code>
                {currentStep?.status && (
                  <Badge tone={stepStatusMeta(currentStep.status).tone}>
                    {stepStatusMeta(currentStep.status).label}
                  </Badge>
                )}
              </span>
              {currentExecution && currentExecution.attempt > 1 && (
                <span className="tool-exec-meta">第 {currentExecution.attempt} 次尝试</span>
              )}
            </div>
          </div>
        </div>
        <dl className="task-facts">
          <div>
            <dt>最高风险</dt>
            <dd>
              <RiskBadge level={maxRisk} />
            </dd>
          </div>
          <div>
            <dt>任务来源</dt>
            <dd>{task.source || "—"}</dd>
          </div>
          <div>
            <dt>任务类型</dt>
            <dd>{task.task_type || "—"}</dd>
          </div>
          <div>
            <dt>已记录事件</dt>
            <dd>{events.length} 条</dd>
          </div>
          <div>
            <dt>步骤耗时</dt>
            <dd className="tabular-nums">
              {totalStepDurationMs > 0 ? formatDurationMs(totalStepDurationMs) : "—"}
            </dd>
          </div>
          <div>
            <dt>Token 用量</dt>
            <dd className="tabular-nums" title={usageTooltip}>
              {usageSummary ? formatTokens(usageSummary.totalTokens) : "—"}
            </dd>
          </div>
        </dl>
      </section>

      {usageSummary && <TokenUsageSummary usage={usageSummary} />}

      {pendingApprovals.length > 0 && (
        <section className="task-section task-section--approval" aria-labelledby={`approval-title-${task.id}`}>
          <div className="section-heading">
            <h3 id={`approval-title-${task.id}`}>待审批</h3>
            <span className="section-count">{pendingApprovals.length} 项</span>
          </div>
          <div className="approval-list">
            {pendingApprovals.map((approval) => (
              <ApprovalCard key={approval.id} approval={approval} />
            ))}
          </div>
        </section>
      )}

      {resolvedApprovals.length > 0 && (
        <Disclosure summary={`已处理审批（${resolvedApprovals.length}）`}>
          <div className="approval-list approval-list--resolved">
            {resolvedApprovals.map((approval) => (
              <ApprovalCard key={approval.id} approval={approval} compact />
            ))}
          </div>
        </Disclosure>
      )}

      <section className="task-section" aria-labelledby={`steps-title-${task.id}`}>
        <div className="section-heading">
          <h3 id={`steps-title-${task.id}`}>执行步骤</h3>
          <span className="section-count">
            {steps.length} 步
            {totalStepDurationMs > 0 ? ` · 共 ${formatDurationMs(totalStepDurationMs)}` : ""}
          </span>
        </div>
        {steps.length === 0 ? (
          <EmptyState icon={ListChecks} title="暂无执行步骤" compact />
        ) : (
          <ol className="task-flow" aria-label="任务执行步骤">
            {steps.map((step) => {
              const meta = stepStatusMeta(step.status);
              const StepIcon = meta.icon;
              const isRunning =
                step.id === currentStep?.id &&
                (task.status === "RUNNING" || task.status === "RETRYING");
              const stepFailures = events.filter(
                (event) =>
                  event.type === "task.step.failed" &&
                  event.payload?.step_id === step.id,
              );
              const stepLiveEvents = stepActivityEvents(events, step.id);
              const durationMs = stepDurations.get(step.id);
              return (
                <li
                  key={step.id}
                  className={`task-flow__node ${isRunning ? "is-running" : ""} ${meta.tone === "danger" ? "has-error" : ""}`}
                >
                  <span className="task-flow__rail" aria-hidden="true">
                    <span className={`step-marker step-marker--${meta.tone}`}>
                      <StepIcon size={14} className={meta.spin ? "spin" : ""} />
                    </span>
                  </span>
                  <details className="task-flow__card" open={isRunning || undefined}>
                    <summary className="step-summary">
                      <span className="step-sequence">{String(step.sequence).padStart(2, "0")}</span>
                      <span className="step-summary__main">
                        <span className="step-summary__title" title={step.title}>{step.title}</span>
                        <span className="step-summary__tool">{step.tool_name || "模型推理"}</span>
                      </span>
                      {stepFailures.length > 0 && (
                        <span className="step-history-failures">失败 {stepFailures.length} 次</span>
                      )}
                      {durationMs !== undefined && (
                        <span
                          className={cx(
                            "step-duration",
                            (step.status === "RUNNING" || step.status === "RETRYING") && "is-live",
                          )}
                          title={`步骤耗时 ${formatDurationMs(durationMs)}`}
                        >
                          {formatDurationMs(durationMs)}
                        </span>
                      )}
                      {step.status === "COMPLETED" ? (
                        <span className="sr-only">已完成</span>
                      ) : (
                        <Badge tone={meta.tone} className="step-status-badge">
                          {meta.label}
                        </Badge>
                      )}
                      <ChevronDown size={14} className="step-summary__chevron" aria-hidden="true" />
                    </summary>
                    <div className="task-flow__details">
                      <StepDetailContent
                        step={step}
                        failures={stepFailures}
                        activities={stepLiveEvents}
                        durationMs={durationMs}
                      />
                    </div>
                  </details>
                </li>
              );
            })}
          </ol>
        )}
      </section>

      {task.result?.content && (
        <section className="task-section task-result" aria-labelledby={`result-title-${task.id}`}>
          <div className="section-heading">
            <h3 id={`result-title-${task.id}`}>{task.status === "FAILED" ? "结果说明" : "最终结果"}</h3>
          </div>
          <div className="task-result__content">
            <MarkdownRenderer content={task.result.content} />
          </div>
        </section>
      )}

      <Disclosure className="events-disclosure" summary={`完整事件日志 · ${events.length} 条`}>
        {events.length === 0 ? (
          <p className="muted-note">暂无记录</p>
        ) : (
          <ol className="event-log">
            {events.map((event) => (
              <li key={event.id}>
                <span className="event-log__time">{formatFullTime(event.created_at)}</span>
                <div>
                  <code className={`event-log__type ${isFailureEvent(event) ? "is-failure" : ""}`}>
                    {taskEventLabel(event.type)}
                  </code>
                  {event.payload && <pre className="event-log__payload">{prettyJson(event.payload)}</pre>}
                </div>
              </li>
            ))}
          </ol>
        )}
      </Disclosure>
    </div>
  );
}

function GeneratedFilesSection({
  taskId,
  files,
  fileAction,
  onOpen,
}: {
  taskId: string;
  files: string[];
  fileAction: { path: string; reveal: boolean } | null;
  onOpen: (path: string, reveal: boolean) => void;
}) {
  if (files.length === 0) return null;
  return (
    <section className="task-section task-deliverables" aria-labelledby={`deliverables-title-${taskId}`}>
      <div className="section-heading">
        <h3 id={`deliverables-title-${taskId}`}>生成文件</h3>
        <span className="section-count">{files.length} 个</span>
      </div>
      <ul className="output-list">
        {files.map((path) => {
          const fileIcon = generatedFileIconMeta(path);
          const TypeIcon = fileIcon.icon;
          return (
          <li key={path} className="generated-file">
            <TypeIcon size={15} className={cx("generated-file__icon", fileIcon.className)} />
            <div className="generated-file__name" title={path}>
              <strong>{fileName(path)}</strong>
              <code>{path}</code>
            </div>
            <div className="generated-file__actions">
              <Button
                variant="ghost"
                size="sm"
                className="generated-file__action"
                icon={<ExternalLink size={15} />}
                aria-label={`打开文件 ${fileName(path)}`}
                title="打开文件"
                loading={fileAction?.path === path && !fileAction.reveal}
                disabled={fileAction !== null}
                onClick={() => onOpen(path, false)}
              />
              <Button
                variant="ghost"
                size="sm"
                className="generated-file__action"
                icon={<FolderOpen size={15} />}
                aria-label={`在文件夹中查看 ${fileName(path)}`}
                title="在文件夹中查看"
                loading={fileAction?.path === path && fileAction.reveal}
                disabled={fileAction !== null}
                onClick={() => onOpen(path, true)}
              />
            </div>
          </li>
          );
        })}
      </ul>
    </section>
  );
}

function StepDetailContent({
  step,
  failures,
  activities = [],
  durationMs,
}: {
  step: TaskStep;
  failures: TaskEvent[];
  activities?: LiveActivity[];
  durationMs?: number;
}) {
  const lastFailure = failures[failures.length - 1];
  const failureText = step.error_message || eventErrorMessage(lastFailure);
  const recentActivities = activities.slice(-8);
  return (
    <>
      <div className="step-meta">
        <RiskBadge level={step.risk_level} compact />
        {step.attempt > 0 && <span>尝试 {step.attempt} 次</span>}
        {durationMs !== undefined && (
          <span className="step-meta__duration">耗时 {formatDurationMs(durationMs)}</span>
        )}
        {step.started_at && (
          <span>
            {step.completed_at
              ? `${formatFullTime(step.started_at)} → ${formatFullTime(step.completed_at)}`
              : `开始于 ${formatFullTime(step.started_at)}`}
          </span>
        )}
      </div>
      {recentActivities.length > 0 && (
        <div className="step-live-log" aria-label="执行动态">
          <strong>执行动态</strong>
          <ul>
            {recentActivities.map((item) => (
              <li key={item.id}>
                <span className="step-live-log__time">{formatFullTime(item.timestamp)}</span>
                <span className="step-live-log__msg" title={item.detail || item.message}>
                  {item.message}
                  {item.detail && <small>{item.detail}</small>}
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
      {(failureText || failures.length > 0) && (
        <div className="step-failure-path" role="note">
          <strong>失败路径</strong>
          {failures.map((event) => (
            <p key={event.id}>
              {formatFullTime(event.created_at)} · {eventErrorMessage(event) || "步骤执行失败"}
            </p>
          ))}
          {failures.length === 0 && failureText && <p>{failureText}</p>}
        </div>
      )}
      <Disclosure className="step-io" summary="工具输入 / 输出">
        <div className="io-grid">
          <div>
            <span className="io-label">输入</span>
            <pre className="json-view">{step.input ? prettyJson(step.input) : "—"}</pre>
          </div>
          <div>
            <span className="io-label">输出</span>
            <pre className="json-view">
              {step.output === undefined || step.output === null || step.output === ""
                ? "—"
                : typeof step.output === "string"
                  ? step.output
                  : prettyJson(step.output)}
            </pre>
          </div>
        </div>
      </Disclosure>
    </>
  );
}

function isFailureEvent(event: TaskEvent): boolean {
  return event.type === "task.failed" || event.type === "task.step.failed" || event.type === "tool.failed";
}

function eventErrorMessage(event?: TaskEvent): string {
  const payload = event?.payload;
  const message = payload?.error ?? payload?.reason;
  return typeof message === "string" ? message : "";
}

function executionWrittenPath(execution: ToolExecution): string | null {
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

function HtmlFileIcon({ size = 15, className }: { size?: number | string; className?: string }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 16 16"
      fill="none"
      className={className}
      aria-hidden="true"
    >
      <rect x="1.75" y="2.25" width="12.5" height="11.5" rx="2.5" stroke="currentColor" strokeWidth="1.4" />
      <path d="M1.75 5.75H14.25" stroke="currentColor" strokeWidth="1.2" opacity="0.65" />
      <path d="M6.4 8.2L4.9 9.7L6.4 11.2" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round" />
      <path d="M9.6 8.2L11.1 9.7L9.6 11.2" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

function generatedFileIconMeta(path: string): { icon: ComponentType<{ size?: number | string; className?: string }>; className: string } {
  const dot = path.lastIndexOf(".");
  const ext = dot >= 0 ? path.slice(dot).toLowerCase() : "";
  switch (ext) {
    case ".html":
    case ".htm":
      return { icon: HtmlFileIcon, className: "is-html" };
    case ".svg":
    case ".png":
    case ".jpg":
    case ".jpeg":
    case ".gif":
    case ".webp":
      return { icon: FileImage, className: "is-image" };
    case ".pdf":
    case ".doc":
    case ".docx":
    case ".md":
    case ".txt":
      return { icon: FileText, className: "is-doc" };
    case ".xls":
    case ".xlsx":
    case ".csv":
      return { icon: FileSpreadsheet, className: "is-sheet" };
    case ".ppt":
    case ".pptx":
      return { icon: Presentation, className: "is-slide" };
    case ".zip":
    case ".rar":
    case ".7z":
    case ".tar":
    case ".gz":
      return { icon: FileArchive, className: "is-archive" };
    case ".mp4":
    case ".mov":
    case ".webm":
      return { icon: FileVideo, className: "is-video" };
    case ".mp3":
    case ".wav":
    case ".ogg":
    case ".flac":
      return { icon: FileAudio, className: "is-audio" };
    case ".json":
    case ".js":
    case ".ts":
    case ".tsx":
    case ".py":
    case ".go":
    case ".css":
    case ".xml":
    case ".yaml":
    case ".yml":
      return { icon: FileCode2, className: "is-code" };
    default:
      return { icon: FileIcon, className: "is-default" };
  }
}

function fileName(path: string): string {
  const parts = path.split(/[\\/]/);
  return parts[parts.length - 1] || path;
}

interface LiveActivity {
  id: string;
  stepId?: string;
  message: string;
  detail?: string;
  timestamp: number;
}

const LIVE_EVENT_TYPES = new Set([
  "task.progress",
  "task.retrying",
  "task.repairing",
  "task.repaired",
  "task.continuing",
  "task.continued",
  "task.finalizing",
]);

function eventToActivity(event: TaskEvent): LiveActivity | null {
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

function stepActivityEvents(events: TaskEvent[], stepId: string): LiveActivity[] {
  const list: LiveActivity[] = [];
  for (const event of events) {
    const item = eventToActivity(event);
    if (item && item.stepId === stepId) list.push(item);
  }
  return list;
}

function latestLiveActivity(events: TaskEvent[]): LiveActivity | null {
  for (let i = events.length - 1; i >= 0; i--) {
    const item = eventToActivity(events[i]);
    if (item) return item;
  }
  return null;
}

function taskEventLabel(type: string): string {
  const labels: Record<string, string> = {
    "task.created": "任务已创建",
    "task.started": "任务开始规划",
    "task.planned": "执行计划已生成",
    "task.running": "任务开始执行",
    "task.progress": "执行动态",
    "task.continuing": "正在规划下一步",
    "task.continued": "已追加后续步骤",
    "task.finalizing": "正在生成最终回复",
    "task.step.started": "步骤开始",
    "task.step.completed": "步骤完成",
    "task.step.failed": "步骤失败",
    "task.retrying": "正在重试",
    "task.repaired": "执行计划已修复",
    "task.repairing": "正在修复执行计划",
    "task.reconciled": "执行计划已检查",
    "task.usage": "模型 Token 用量",
    "task.waiting_approval": "等待审批",
    "task.waiting_input": "等待输入",
    "task.paused": "任务已暂停",
    "task.resumed": "任务已继续",
    "task.completed": "任务已完成",
    "task.failed": "任务执行失败",
    "task.cancelled": "任务已取消",
    "tool.started": "工具开始执行",
    "tool.completed": "工具执行完成",
    "tool.failed": "工具执行失败",
    "approval.requested": "已发起审批",
    "approval.approved": "审批已通过",
    "approval.rejected": "审批未通过",
    "approval.cancelled": "审批已取消",
  };
  return labels[type] ?? type;
}

interface StageTokenUsage {
  stage: string;
  label: string;
  promptTokens: number;
  completionTokens: number;
  totalTokens: number;
  calls: number;
}

interface TaskUsageSummary {
  promptTokens: number;
  completionTokens: number;
  totalTokens: number;
  calls: number;
  stages: StageTokenUsage[];
}

const USAGE_STAGE_LABELS: Record<string, string> = {
  planning: "规划",
  repairing: "失败修复",
  reconciling: "修复复核",
  continuing: "续规划",
  finalizing: "结果汇总",
};

const USAGE_STAGE_ORDER = ["planning", "repairing", "reconciling", "continuing", "finalizing"];

function readPositiveNumber(value: unknown): number {
  return typeof value === "number" && Number.isFinite(value) && value > 0 ? value : 0;
}

function resolveStepDurationMs(step: TaskStep, events: TaskEvent[], nowMs?: number): number | undefined {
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

function summarizeTaskUsage(events: TaskEvent[]): TaskUsageSummary | null {
  let promptTokens = 0;
  let completionTokens = 0;
  let totalTokens = 0;
  let calls = 0;
  const stageMap = new Map<string, StageTokenUsage>();

  for (const event of events) {
    if (event.type !== "task.usage" || !event.payload) continue;
    const prompt = readPositiveNumber(event.payload.prompt_tokens);
    const completion = readPositiveNumber(event.payload.completion_tokens);
    const total = readPositiveNumber(event.payload.total_tokens) || prompt + completion;
    if (prompt <= 0 && completion <= 0 && total <= 0) continue;

    const rawStage = typeof event.payload.stage === "string" ? event.payload.stage.trim() : "";
    const stage = rawStage || "other";
    promptTokens += prompt;
    completionTokens += completion;
    totalTokens += total;
    calls += 1;

    const existing = stageMap.get(stage);
    if (existing) {
      existing.promptTokens += prompt;
      existing.completionTokens += completion;
      existing.totalTokens += total;
      existing.calls += 1;
    } else {
      stageMap.set(stage, {
        stage,
        label: USAGE_STAGE_LABELS[stage] ?? (rawStage || "其他"),
        promptTokens: prompt,
        completionTokens: completion,
        totalTokens: total,
        calls: 1,
      });
    }
  }

  if (calls === 0 || totalTokens <= 0) return null;

  const stages = Array.from(stageMap.values()).sort((a, b) => {
    const ai = USAGE_STAGE_ORDER.indexOf(a.stage);
    const bi = USAGE_STAGE_ORDER.indexOf(b.stage);
    if (ai >= 0 && bi >= 0) return ai - bi;
    if (ai >= 0) return -1;
    if (bi >= 0) return 1;
    return b.totalTokens - a.totalTokens;
  });

  return { promptTokens, completionTokens, totalTokens, calls, stages };
}

function TokenUsageSummary({ usage, compact = false }: { usage: TaskUsageSummary; compact?: boolean }) {
  const summaryText = `Token 用量 · ${formatTokenCount(usage.totalTokens)}（输入 ${formatTokenCount(usage.promptTokens)} / 输出 ${formatTokenCount(usage.completionTokens)}）`;
  return (
    <Disclosure
      className={cx("task-usage", compact && "task-usage--compact")}
      summary={compact ? `Token · ${formatTokens(usage.totalTokens)}` : summaryText}
    >
      <div className="task-usage__totals">
        <span>输入 <strong>{formatTokenCount(usage.promptTokens)}</strong></span>
        <span>输出 <strong>{formatTokenCount(usage.completionTokens)}</strong></span>
        <span>合计 <strong>{formatTokenCount(usage.totalTokens)}</strong></span>
        <span className="task-usage__calls">{usage.calls} 次调用</span>
      </div>
      {usage.stages.length > 0 && (
        <ul className="task-usage__stages" aria-label="分阶段 Token 用量">
          {usage.stages.map((item) => (
            <li key={item.stage}>
              <span className="task-usage__stage-label">
                {item.label}
                {item.calls > 1 && <small>×{item.calls}</small>}
              </span>
              <span className="task-usage__stage-values">
                <span>↑{formatTokenCount(item.promptTokens)}</span>
                <span>↓{formatTokenCount(item.completionTokens)}</span>
                <strong>{formatTokenCount(item.totalTokens)}</strong>
              </span>
            </li>
          ))}
        </ul>
      )}
    </Disclosure>
  );
}
