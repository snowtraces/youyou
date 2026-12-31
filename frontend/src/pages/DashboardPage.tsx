import {
  ArrowRight,
  CheckCircle2,
  ListChecks,
  MessageSquare,
} from "lucide-react";
import {
  cx,
  formatAgo,
  formatFullTime,
  formatIn,
  statTone,
  taskStatusMeta,
} from "../lib/format";
import { useAppStore } from "../store/AppStore";
import { ApprovalCard } from "../components/ApprovalCard";
import { EmptyState } from "../components/ui";

export function DashboardPage() {
  const { snapshot, navigate, selectTask, selectedTaskId } = useAppStore();
  if (!snapshot) return null;

  const tasks = snapshot.tasks ?? [];
  const approvals = snapshot.approvals ?? [];
  const pendingApprovals = approvals.filter((item) => item.status === "pending");
  const recentTasks = [...tasks].sort((a, b) => b.updated_at - a.updated_at).slice(0, 5);
  const memories = snapshot.memories ?? [];
  const tools = snapshot.tools ?? [];
  const enabledTools = tools.filter((item) => item.enabled).length;
  const activeTasks = tasks.filter((task) =>
    ["PENDING", "PLANNING", "RUNNING", "WAITING_APPROVAL", "WAITING_INPUT", "RETRYING"].includes(task.status),
  ).length;
  const nextSchedule = [...(snapshot.schedules ?? [])]
    .filter((job) => job.enabled && job.next_run_at)
    .sort((a, b) => (a.next_run_at ?? 0) - (b.next_run_at ?? 0))[0];
  const health = snapshot.health;
  const settings = snapshot.settings;
  const voiceLabel =
    settings.asr_provider === "disabled" ? "已关闭" : health.asr_configured ? "可使用" : "待准备";

  return (
    <div className="dashboard-page">
      <div className="dashboard-toolbar">
        <div className="dashboard-toolbar__actions">
          <button type="button" className="btn btn--primary btn--sm" onClick={() => navigate("chat")}>
            <MessageSquare size={14} aria-hidden="true" />
            <span>开始对话</span>
          </button>
          <button type="button" className="btn btn--secondary btn--sm" onClick={() => navigate("tasks")}>
            <ListChecks size={14} aria-hidden="true" />
            <span>查看任务</span>
          </button>
        </div>
      </div>

      <section className="metric-strip" aria-label="工作台指标">
        <MetricCard
          label="待审批"
          value={pendingApprovals.length}
          suffix="项"
          onClick={() => navigate("tasks", { status: "WAITING_APPROVAL" })}
        />
        <MetricCard
          label="在办任务"
          value={activeTasks}
          suffix="项"
          onClick={() => navigate("tasks", { status: "ACTIVE" })}
        />
        <MetricCard
          label="记忆"
          value={memories.length}
          suffix="条"
          onClick={() => navigate("memories")}
        />
        <MetricCard
          label="启用工具"
          value={`${enabledTools}/${tools.length}`}
          suffix=""
          onClick={() => navigate("tools")}
        />
      </section>

      <div className="dashboard-grid">
        <div className="dashboard-grid__main">
          {pendingApprovals.length > 0 ? (
            <section className="panel dashboard-approvals" aria-labelledby="dashboard-approvals-title">
              <div className="panel__head">
                <h3 id="dashboard-approvals-title">待审批</h3>
                <button
                  type="button"
                  className="link-btn"
                  onClick={() => navigate("tasks", { status: "WAITING_APPROVAL" })}
                >
                  全部 {pendingApprovals.length} 项
                  <ArrowRight size={13} aria-hidden="true" />
                </button>
              </div>
              <div className="dashboard-approval-list">
                {pendingApprovals.slice(0, 1).map((approval) => (
                  <ApprovalCard key={approval.id} approval={approval} compact />
                ))}
                {pendingApprovals.length > 1 && (
                  <button
                    type="button"
                    className="approval-more"
                    onClick={() => navigate("tasks", { status: "WAITING_APPROVAL" })}
                  >
                    另有 {pendingApprovals.length - 1} 项待审批
                  </button>
                )}
              </div>
            </section>
          ) : (
            <div className="approval-calm-bar" role="status">
              <CheckCircle2 size={14} className="tone-success" aria-hidden="true" />
              <span>当前没有待审批操作</span>
            </div>
          )}

          <section className="panel" aria-labelledby="recent-tasks-title">
            <div className="panel__head">
              <h3 id="recent-tasks-title">最近任务</h3>
              <button type="button" className="link-btn" onClick={() => navigate("tasks")}>
                全部任务
                <ArrowRight size={13} aria-hidden="true" />
              </button>
            </div>
            {recentTasks.length === 0 ? (
              <EmptyState icon={ListChecks} title="暂无任务" compact />
            ) : (
              <ul className="recent-task-list">
                {recentTasks.map((task) => {
                  const meta = taskStatusMeta(task.status);
                  const Icon = meta.icon;
                  return (
                    <li key={task.id}>
                      <button
                        type="button"
                        className={cx("recent-task", selectedTaskId === task.id && "is-selected")}
                        onClick={() => selectTask(task.id)}
                      >
                        <span className={cx("recent-task__status", `tone-${meta.tone}`)}>
                          <Icon size={14} className={cx(meta.spin && "spin")} aria-hidden="true" />
                        </span>
                        <span className="recent-task__body">
                          <span className="recent-task__title">{task.title}</span>
                          <span className="recent-task__meta">
                            {meta.label} · {formatAgo(task.updated_at)}
                          </span>
                        </span>
                      </button>
                    </li>
                  );
                })}
              </ul>
            )}
          </section>
        </div>

        <div className="dashboard-grid__side">
          <section className="panel system-panel" aria-labelledby="system-title">
            <div className="panel__head">
              <h3 id="system-title">系统状态</h3>
              <span className="system-version">v{health.version}</span>
            </div>
            <dl className="system-ledger">
              <div>
                <dt>模型服务</dt>
                <dd className={statTone(health.model_configured)}>
                  {health.model_configured ? "已就绪" : "未配置"}
                </dd>
              </div>
              <div>
                <dt>本地语音</dt>
                <dd className={statTone(health.asr_configured)}>
                  {voiceLabel}
                </dd>
              </div>
              <div>
                <dt>注册工具</dt>
                <dd>{health.tools_registered} 个 · {enabledTools} 启用</dd>
              </div>
              <div>
                <dt>本地数据库</dt>
                <dd className="ledger-path" title={health.database_path}>
                  {health.database_path || "—"}
                </dd>
              </div>
              <div>
                <dt>下一项计划</dt>
                <dd className="system-schedule">
                  {nextSchedule ? (
                    <>
                      <span>{nextSchedule.name}</span>
                      <small>{formatFullTime(nextSchedule.next_run_at)} · {formatIn(nextSchedule.next_run_at)}</small>
                    </>
                  ) : (
                    "暂无计划"
                  )}
                </dd>
              </div>
            </dl>
          </section>
        </div>
      </div>
    </div>
  );
}

function MetricCard({
  label,
  value,
  suffix,
  onClick,
}: {
  label: string;
  value: number | string;
  suffix: string;
  onClick: () => void;
}) {
  return (
    <button type="button" className="metric-card" onClick={onClick}>
      <span className="metric-card__head">
        <span>{label}</span>
      </span>
      <span className="metric-card__value">
        {value}
        {suffix && <small>{suffix}</small>}
      </span>
    </button>
  );
}
