import { useRef, useState } from "react";
import {
  AlertTriangle,
  CalendarClock,
  CheckCircle2,
  History,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Trash2,
  XCircle,
} from "lucide-react";
import {
  ScheduleType,
  type ScheduleInput,
  type ScheduleJob,
  type ScheduleRun,
} from "../api/types";
import { Badge, Button, ConfirmDialog, EmptyState, InlineNotice, Modal, SkeletonRows, Switch } from "../components/ui";
import {
  cx,
  errorMessage,
  formatFullTime,
  formatIn,
  formatInterval,
  scheduleTypeText,
  statusTone,
} from "../lib/format";
import { useAppStore } from "../store/AppStore";

const TIMEZONES = [
  "Asia/Shanghai",
  "Asia/Tokyo",
  "Asia/Singapore",
  "Europe/London",
  "America/New_York",
  "UTC",
  "Local",
];

const CATCHUP_LABELS: Record<string, string> = {
  all: "补跑全部错过的执行",
  skip: "跳过错过的执行",
  latest: "只补跑最近一次",
};

const WEEKDAYS = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"];

type IntervalUnit = "seconds" | "minutes" | "hours";

interface ScheduleForm {
  name: string;
  prompt: string;
  type: ScheduleType;
  onceAt: string;
  timeOfDay: string;
  weekday: number;
  timezone: string;
  catchup: string;
  intervalValue: string;
  intervalUnit: IntervalUnit;
  enabled: boolean;
}

function toLocalInput(timestamp: number): string {
  const date = new Date(timestamp);
  const pad = (value: number) => String(value).padStart(2, "0");
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

function defaultForm(): ScheduleForm {
  const next = new Date(Date.now() + 60 * 60 * 1000);
  next.setMinutes(0, 0, 0);
  return {
    name: "",
    prompt: "",
    type: ScheduleType.ScheduleDaily,
    onceAt: toLocalInput(next.getTime()),
    timeOfDay: "09:00",
    weekday: 1,
    timezone: "Asia/Shanghai",
    catchup: "skip",
    intervalValue: "60",
    intervalUnit: "minutes",
    enabled: true,
  };
}

function formFromJob(job: ScheduleJob): ScheduleForm {
  let intervalValue = String(job.interval_seconds ?? 3600);
  let intervalUnit: IntervalUnit = "seconds";
  const seconds = job.interval_seconds ?? 3600;
  if (seconds % 3600 === 0) {
    intervalValue = String(seconds / 3600);
    intervalUnit = "hours";
  } else if (seconds % 60 === 0) {
    intervalValue = String(seconds / 60);
    intervalUnit = "minutes";
  }
  return {
    name: job.name,
    prompt: job.prompt,
    type: job.schedule_type,
    onceAt: toLocalInput(job.run_at && job.run_at > 0 ? job.run_at : Date.now() + 3600000),
    timeOfDay: job.time_of_day || "09:00",
    weekday: job.weekday ?? 1,
    timezone: job.timezone || "Local",
    catchup: job.catchup_policy || "skip",
    intervalValue,
    intervalUnit,
    enabled: job.enabled,
  };
}

type FormErrors = Partial<Record<"name" | "prompt" | "onceAt" | "timeOfDay" | "interval" | "form", string>>;

function runStatusLabel(status: string): string {
  switch (status) {
    case "completed":
      return "已完成";
    case "failed":
      return "失败";
    case "cancelled":
      return "已取消";
    case "running":
      return "执行中";
    case "pending":
      return "待执行";
    default:
      return status || "未知";
  }
}

export function SchedulesPage() {
  const { api, snapshot, refreshDashboard, navigate, toast } = useAppStore();
  const schedules = snapshot?.schedules ?? [];
  const [formOpen, setFormOpen] = useState(false);
  const [editing, setEditing] = useState<ScheduleJob | null>(null);
  const [form, setForm] = useState<ScheduleForm>(() => defaultForm());
  const [errors, setErrors] = useState<FormErrors>({});
  const [submitting, setSubmitting] = useState(false);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<ScheduleJob | null>(null);
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [historyJob, setHistoryJob] = useState<ScheduleJob | null>(null);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [historyRuns, setHistoryRuns] = useState<ScheduleRun[]>([]);
  const [historyLoading, setHistoryLoading] = useState(false);
  const [historyError, setHistoryError] = useState<string | null>(null);
  const historyRequestRef = useRef(0);

  const enabledCount = schedules.filter((job) => job.enabled).length;
  const knownTimezones = [...new Set([...TIMEZONES, form.timezone].filter(Boolean))];

  const openCreate = () => {
    setEditing(null);
    setForm(defaultForm());
    setErrors({});
    setFormOpen(true);
  };

  const openEdit = (job: ScheduleJob) => {
    setEditing(job);
    setForm(formFromJob(job));
    setErrors({});
    setFormOpen(true);
  };

  const updateForm = <K extends keyof ScheduleForm>(key: K, value: ScheduleForm[K]) => {
    setForm((prev) => ({ ...prev, [key]: value }));
    setErrors((prev) => ({ ...prev, [key]: undefined, form: undefined }));
  };

  const validate = (): FormErrors => {
    const next: FormErrors = {};
    if (!form.name.trim()) next.name = "请填写定时任务名称。";
    if (!form.prompt.trim()) next.prompt = "请填写每次自动执行的内容（prompt）。";
    if (form.type === ScheduleType.ScheduleOnce) {
      const timestamp = new Date(form.onceAt).getTime();
      if (!form.onceAt || Number.isNaN(timestamp)) next.onceAt = "请选择一次性的执行时间。";
      else if (timestamp <= Date.now()) next.onceAt = "执行时间必须晚于当前时间。";
    }
    if (form.type === ScheduleType.ScheduleDaily || form.type === ScheduleType.ScheduleWeekly) {
      if (!/^([01]\d|2[0-3]):[0-5]\d$/.test(form.timeOfDay)) next.timeOfDay = "时间格式应为 HH:MM。";
    }
    if (form.type === ScheduleType.ScheduleInterval) {
      const value = Number(form.intervalValue);
      if (!form.intervalValue.trim() || !Number.isFinite(value) || value <= 0) {
        next.interval = "间隔必须是大于 0 的数字。";
      }
    }
    return next;
  };

  const buildInput = (): ScheduleInput => {
    const factor = form.intervalUnit === "hours" ? 3600 : form.intervalUnit === "minutes" ? 60 : 1;
    return {
      ...(editing ? { id: editing.id } : {}),
      name: form.name.trim(),
      prompt: form.prompt.trim(),
      schedule_type: form.type,
      run_at: form.type === ScheduleType.ScheduleOnce ? new Date(form.onceAt).getTime() : undefined,
      time_of_day: form.type === ScheduleType.ScheduleDaily || form.type === ScheduleType.ScheduleWeekly ? form.timeOfDay : undefined,
      weekday: form.type === ScheduleType.ScheduleWeekly ? form.weekday : undefined,
      interval_seconds: form.type === ScheduleType.ScheduleInterval ? Math.round(Number(form.intervalValue) * factor) : undefined,
      timezone: form.timezone,
      catchup_policy: form.catchup,
      enabled: form.enabled,
    };
  };

  const submitForm = async () => {
    if (submitting) return;
    const nextErrors = validate();
    setErrors(nextErrors);
    if (Object.keys(nextErrors).length > 0) return;
    setSubmitting(true);
    try {
      const saved = await api.SaveSchedule(buildInput());
      if (!saved) throw new Error("定时任务保存失败，请稍后重试。");
      await refreshDashboard(true);
      setFormOpen(false);
      toast("success", editing ? "定时任务已更新" : "定时任务已创建");
    } catch (error) {
      const message = errorMessage(error);
      setErrors({ form: message });
      toast("error", message);
    } finally {
      setSubmitting(false);
    }
  };

  const toggleEnabled = async (job: ScheduleJob, enabled: boolean) => {
    setBusyKey(`toggle:${job.id}`);
    try {
      const updated = await api.SetScheduleEnabled(job.id, enabled);
      if (!updated) throw new Error("更新启用状态失败，请稍后重试。");
      await refreshDashboard(true);
      toast("success", enabled ? `已启用「${job.name}」` : `已暂停「${job.name}」`);
    } catch (error) {
      toast("error", errorMessage(error));
    } finally {
      setBusyKey(null);
    }
  };

  const runNow = async (job: ScheduleJob) => {
    setBusyKey(`run:${job.id}`);
    try {
      const run = await api.RunScheduleNow(job.id);
      if (!run) throw new Error("触发定时任务失败，请稍后重试。");
      await refreshDashboard(true);
      toast("success", `已立即触发「${job.name}」，任务正在后台执行。`);
    } catch (error) {
      toast("error", errorMessage(error));
    } finally {
      setBusyKey(null);
    }
  };

  const loadHistory = async (jobId: string) => {
    const request = ++historyRequestRef.current;
    setHistoryLoading(true);
    setHistoryError(null);
    try {
      const runs = await api.ListScheduleRuns(jobId, 50);
      if (request !== historyRequestRef.current) return;
      setHistoryRuns(runs ?? []);
    } catch (error) {
      if (request !== historyRequestRef.current) return;
      setHistoryRuns([]);
      setHistoryError(errorMessage(error));
    } finally {
      if (request === historyRequestRef.current) setHistoryLoading(false);
    }
  };

  const openHistory = (job: ScheduleJob) => {
    setHistoryJob(job);
    setHistoryRuns([]);
    setHistoryOpen(true);
    void loadHistory(job.id);
  };

  const closeHistory = () => {
    if (historyLoading) {
      // Invalidate in-flight responses so they don't update a closed modal.
      historyRequestRef.current += 1;
    }
    setHistoryOpen(false);
  };

  const confirmDelete = async () => {
    if (!deleteTarget || deleteBusy) return;
    setDeleteBusy(true);
    try {
      await api.DeleteSchedule(deleteTarget.id);
      await refreshDashboard(true);
      if (historyJob?.id === deleteTarget.id) {
        setHistoryOpen(false);
        setHistoryJob(null);
      }
      toast("success", `已删除定时任务「${deleteTarget.name}」`);
      setDeleteTarget(null);
    } catch (error) {
      toast("error", errorMessage(error));
    } finally {
      setDeleteBusy(false);
    }
  };

  return (
    <div className="schedules-page">
      <div className="list-toolbar list-toolbar--page">
        <span className="muted-note">
          {schedules.length === 0 ? "暂无定时任务" : `${enabledCount} 个计划已启用`}
        </span>
        <Button variant="primary" icon={<Plus size={16} />} onClick={openCreate}>
          新建定时任务
        </Button>
      </div>

      {schedules.length === 0 ? (
        <div className="panel">
          <EmptyState
            icon={CalendarClock}
            title="暂无定时任务"
            action={<Button variant="primary" icon={<Plus size={16} />} onClick={openCreate}>新建定时任务</Button>}
          />
        </div>
      ) : (
        <div className="schedule-list">
          {schedules.map((job) => {
            const toggleBusy = busyKey === `toggle:${job.id}`;
            const runBusy = busyKey === `run:${job.id}`;
            return (
              <article key={job.id} className={cx("schedule-card", !job.enabled && "is-paused")}>
                <div className="schedule-card__main">
                  <div className="schedule-card__copy">
                    <div className="schedule-card__title">
                      <h3>{job.name}</h3>
                      <Badge tone={job.enabled ? "success" : "neutral"}>
                        {job.enabled ? "已启用" : "已暂停"}
                      </Badge>
                    </div>
                    <p className="schedule-card__prompt">{job.prompt}</p>
                    <div className="schedule-card__meta">
                      <span>{scheduleTypeText(job)}</span>
                      <span>{job.timezone}</span>
                      <span>{CATCHUP_LABELS[job.catchup_policy] ?? job.catchup_policy}</span>
                      {job.schedule_type === "interval" && job.interval_seconds ? (
                        <span>间隔 {formatInterval(job.interval_seconds)}</span>
                      ) : null}
                    </div>
                  </div>
                </div>

                <dl className="schedule-card__times">
                  <div>
                    <dt>下次执行</dt>
                    <dd>
                      {job.enabled && job.next_run_at
                        ? formatFullTime(job.next_run_at)
                        : "—"}
                      {job.enabled && job.next_run_at ? <small>{formatIn(job.next_run_at)}</small> : null}
                    </dd>
                  </div>
                  <div>
                    <dt>上次执行</dt>
                    <dd>{job.last_run_at ? formatFullTime(job.last_run_at) : "尚未执行"}</dd>
                  </div>
                </dl>

                <div className="schedule-card__controls">
                  <div className="schedule-toggle">
                    <Switch
                      checked={job.enabled}
                      disabled={busyKey !== null}
                      onChange={(next) => void toggleEnabled(job, next)}
                      label={job.enabled ? `暂停定时任务 ${job.name}` : `启用定时任务 ${job.name}`}
                    />
                    <span>{toggleBusy ? "更新中…" : job.enabled ? "自动运行" : "已暂停"}</span>
                  </div>
                  <div className="schedule-card__buttons">
                    <Button
                      size="sm"
                      icon={<Play size={14} />}
                      loading={runBusy}
                      disabled={busyKey !== null}
                      onClick={() => void runNow(job)}
                    >
                      立即执行
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      icon={<History size={14} />}
                      disabled={busyKey !== null}
                      onClick={() => openHistory(job)}
                    >
                      运行历史
                    </Button>
                    <button
                      type="button"
                      className="icon-btn icon-btn--small"
                      aria-label={`编辑定时任务 ${job.name}`}
                      title="编辑"
                      disabled={busyKey !== null}
                      onClick={() => openEdit(job)}
                    >
                      <Pencil size={15} aria-hidden="true" />
                    </button>
                    <button
                      type="button"
                      className="icon-btn icon-btn--small icon-btn--danger"
                      aria-label={`删除定时任务 ${job.name}`}
                      title="删除"
                      disabled={busyKey !== null}
                      onClick={() => setDeleteTarget(job)}
                    >
                      <Trash2 size={15} aria-hidden="true" />
                    </button>
                  </div>
                </div>
              </article>
            );
          })}
        </div>
      )}

      <Modal
        open={formOpen}
        onClose={() => !submitting && setFormOpen(false)}
        title={editing ? "编辑定时任务" : "新建定时任务"}
        size="lg"
        busy={submitting}
        icon={CalendarClock}
        footer={
          <>
            <Button onClick={() => setFormOpen(false)} disabled={submitting}>
              取消
            </Button>
            <Button variant="primary" onClick={() => void submitForm()} loading={submitting}>
              {editing ? "保存修改" : "创建任务"}
            </Button>
          </>
        }
      >
        <div className="form-grid">
          {errors.form && (
            <div className="form-span-2">
              <InlineNotice tone="danger" title="保存失败">{errors.form}</InlineNotice>
            </div>
          )}
          <div className="field form-span-2">
            <label htmlFor="schedule-name">名称 <span className="required-mark">*</span></label>
            <input
              id="schedule-name"
              data-autofocus
              value={form.name}
              maxLength={80}
              onChange={(event) => updateForm("name", event.target.value)}
              placeholder="例如：每日知识库简报"
              aria-invalid={Boolean(errors.name) || undefined}
              aria-describedby={errors.name ? "schedule-name-error" : undefined}
            />
            {errors.name && <p className="field-error" id="schedule-name-error" role="alert">{errors.name}</p>}
          </div>
          <div className="field form-span-2">
            <label htmlFor="schedule-prompt">执行内容 prompt <span className="required-mark">*</span></label>
            <textarea
              id="schedule-prompt"
              rows={3}
              value={form.prompt}
              onChange={(event) => updateForm("prompt", event.target.value)}
              placeholder="输入每次执行的内容"
              aria-invalid={Boolean(errors.prompt) || undefined}
              aria-describedby={errors.prompt ? "schedule-prompt-error" : undefined}
            />
            {errors.prompt && <p className="field-error" id="schedule-prompt-error" role="alert">{errors.prompt}</p>}
          </div>

          <div className="field form-span-2">
            <label id="schedule-type-label">调度类型</label>
            <div className="segmented-control" role="group" aria-labelledby="schedule-type-label">
              {[
                { value: ScheduleType.ScheduleOnce, label: "单次" },
                { value: ScheduleType.ScheduleDaily, label: "每天" },
                { value: ScheduleType.ScheduleWeekly, label: "每周" },
                { value: ScheduleType.ScheduleInterval, label: "固定间隔" },
              ].map((option) => (
                <button
                  key={option.value}
                  type="button"
                  className={cx(form.type === option.value && "is-active")}
                  aria-pressed={form.type === option.value}
                  onClick={() => updateForm("type", option.value)}
                >
                  {option.label}
                </button>
              ))}
            </div>
          </div>

          {form.type === ScheduleType.ScheduleOnce && (
            <div className="field form-span-2">
              <label htmlFor="schedule-once">执行时间 <span className="required-mark">*</span></label>
              <input
                id="schedule-once"
                type="datetime-local"
                value={form.onceAt}
                min={toLocalInput(Date.now())}
                onChange={(event) => updateForm("onceAt", event.target.value)}
                aria-invalid={Boolean(errors.onceAt) || undefined}
                aria-describedby={errors.onceAt ? "schedule-once-error" : undefined}
              />
              {errors.onceAt && <p className="field-error" id="schedule-once-error" role="alert">{errors.onceAt}</p>}
            </div>
          )}

          {(form.type === ScheduleType.ScheduleDaily || form.type === ScheduleType.ScheduleWeekly) && (
            <div className="field">
              <label htmlFor="schedule-time">每日时间 <span className="required-mark">*</span></label>
              <input
                id="schedule-time"
                type="time"
                value={form.timeOfDay}
                onChange={(event) => updateForm("timeOfDay", event.target.value)}
                aria-invalid={Boolean(errors.timeOfDay) || undefined}
              />
              {errors.timeOfDay && <p className="field-error" role="alert">{errors.timeOfDay}</p>}
            </div>
          )}

          {form.type === ScheduleType.ScheduleWeekly && (
            <div className="field">
              <label htmlFor="schedule-weekday">星期</label>
              <select
                id="schedule-weekday"
                value={form.weekday}
                onChange={(event) => updateForm("weekday", Number(event.target.value))}
              >
                {WEEKDAYS.map((label, index) => (
                  <option key={label} value={index}>{label}</option>
                ))}
              </select>
            </div>
          )}

          {form.type === ScheduleType.ScheduleInterval && (
            <div className="field form-span-2">
              <label htmlFor="schedule-interval">固定间隔 <span className="required-mark">*</span></label>
              <div className="field-combo">
                <input
                  id="schedule-interval"
                  type="number"
                  min={1}
                  step={1}
                  inputMode="numeric"
                  value={form.intervalValue}
                  onChange={(event) => updateForm("intervalValue", event.target.value)}
                  aria-invalid={Boolean(errors.interval) || undefined}
                  aria-describedby={errors.interval ? "schedule-interval-error" : undefined}
                />
                <select
                  aria-label="间隔单位"
                  value={form.intervalUnit}
                  onChange={(event) => updateForm("intervalUnit", event.target.value as IntervalUnit)}
                >
                  <option value="seconds">秒</option>
                  <option value="minutes">分钟</option>
                  <option value="hours">小时</option>
                </select>
              </div>
              {errors.interval && <p className="field-error" id="schedule-interval-error" role="alert">{errors.interval}</p>}
            </div>
          )}

          <div className="field">
            <label htmlFor="schedule-timezone">时区</label>
            <select
              id="schedule-timezone"
              value={form.timezone}
              onChange={(event) => updateForm("timezone", event.target.value)}
            >
              {knownTimezones.map((zone) => (
                <option key={zone} value={zone}>{zone === "Local" ? "Local（跟随本机）" : zone}</option>
              ))}
            </select>
          </div>

          <div className="field">
            <label htmlFor="schedule-catchup">错过执行时</label>
            <select
              id="schedule-catchup"
              value={form.catchup}
              onChange={(event) => updateForm("catchup", event.target.value)}
            >
              <option value="skip">跳过</option>
              <option value="latest">只补跑最近一次</option>
              <option value="all">全部补跑</option>
            </select>
          </div>

          <div className="form-span-2 toggle-field">
            <div>
              <label htmlFor="schedule-enabled" className="toggle-label">创建后立即启用</label>
            </div>
            <Switch
              checked={form.enabled}
              onChange={(next) => updateForm("enabled", next)}
              label="启用定时任务"
            />
          </div>
        </div>
      </Modal>

      <ConfirmDialog
        open={deleteTarget !== null}
        onClose={() => !deleteBusy && setDeleteTarget(null)}
        onConfirm={() => void confirmDelete()}
        title="删除这个定时任务？"
        description={deleteTarget ? `删除「${deleteTarget.name}」及运行历史，已创建的任务不受影响。` : ""}
        confirmLabel="删除定时任务"
        busy={deleteBusy}
      />

      <Modal
        open={historyOpen}
        onClose={closeHistory}
        title={historyJob ? `运行历史 · ${historyJob.name}` : "运行历史"}
        size="lg"
        icon={History}
        footer={
          <>
            <Button
              icon={<RefreshCw size={14} />}
              disabled={historyLoading || !historyJob}
              onClick={() => historyJob && void loadHistory(historyJob.id)}
            >
              刷新
            </Button>
            <Button variant="primary" onClick={closeHistory}>关闭</Button>
          </>
        }
      >
        {historyLoading ? (
          <SkeletonRows count={3} />
        ) : historyError ? (
          <EmptyState
            icon={AlertTriangle}
            title="加载失败"
            description={historyError}
            compact
            action={
              historyJob && (
                <Button size="sm" icon={<RefreshCw size={14} />} onClick={() => void loadHistory(historyJob.id)}>
                  重试
                </Button>
              )
            }
          />
        ) : historyRuns.length === 0 ? (
          <EmptyState
            icon={History}
            title="暂无运行记录"
            compact
          />
        ) : (
          <ul className="run-list">
            {historyRuns.map((run) => {
              const taskExists = snapshot?.tasks?.some((task) => task.id === run.task_id);
              return (
                <li key={run.id} className="run-row">
                  <span className={cx("run-row__icon", `tone-${statusTone(run.status)}`)}>
                    {run.status === "failed" ? <XCircle size={17} aria-hidden="true" /> : run.status === "running" ? <RefreshCw size={17} className="spin" aria-hidden="true" /> : <CheckCircle2 size={17} aria-hidden="true" />}
                  </span>
                  <div className="run-row__body">
                    <div className="run-row__title">
                      <Badge tone={statusTone(run.status)}>{runStatusLabel(run.status)}</Badge>
                      <strong>预定 {formatFullTime(run.scheduled_for)}</strong>
                    </div>
                    <p>
                      {run.trigger_type === "manual" ? "手动触发" : "按计划触发"} · 创建于 {formatFullTime(run.created_at)}
                    </p>
                    <code className="run-task-id">任务 {run.task_id}</code>
                  </div>
                  {taskExists && (
                    <Button
                      size="sm"
                      variant="soft"
                      onClick={() => {
                        setHistoryOpen(false);
                        navigate("tasks", { taskId: run.task_id });
                      }}
                    >
                      查看任务
                    </Button>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </Modal>
    </div>
  );
}
