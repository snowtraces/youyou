import { useEffect, useMemo, useState } from "react";
import { ListChecks, RefreshCw, Search, X } from "lucide-react";
import type { Task } from "../api/types";
import { Badge, EmptyState } from "../components/ui";
import { TaskDetailView } from "../components/TaskDetailView";
import { cx, formatAgo, taskStatusMeta } from "../lib/format";
import { useAppStore } from "../store/AppStore";

const FILTERS: Array<{ key: string; label: string }> = [
  { key: "all", label: "全部" },
  { key: "WAITING_APPROVAL", label: "待审批" },
  { key: "ACTIVE", label: "进行中" },
  { key: "PAUSED", label: "已暂停" },
  { key: "COMPLETED", label: "已完成" },
  { key: "FAILED", label: "失败 / 取消" },
];

const STATUS_ORDER: Record<string, number> = {
  WAITING_APPROVAL: 0,
  RUNNING: 1,
  PLANNING: 2,
  RETRYING: 3,
  WAITING_INPUT: 4,
  PAUSED: 5,
  PENDING: 6,
  COMPLETED: 7,
  FAILED: 8,
  CANCELLED: 9,
};

function matchesFilter(task: Task, filter: string): boolean {
  if (filter === "all") return true;
  if (filter === "ACTIVE") {
    return ["PENDING", "PLANNING", "RUNNING", "WAITING_INPUT", "RETRYING"].includes(task.status);
  }
  if (filter === "FAILED") return task.status === "FAILED" || task.status === "CANCELLED";
  return task.status === filter;
}

export function TasksPage() {
  const { snapshot, route, navigate, selectedTaskId, selectTask, refreshDashboard } = useAppStore();
  const [search, setSearch] = useState("");
  const tasks = snapshot?.tasks ?? [];
  const activeFilter = FILTERS.some((item) => item.key === route.status) ? route.status! : "all";

  const filtered = useMemo(() => {
    const query = search.trim().toLowerCase();
    return [...tasks]
      .filter((task) => matchesFilter(task, activeFilter))
      .filter((task) => {
        if (!query) return true;
        return `${task.title} ${task.description} ${task.id} ${task.source} ${task.task_type}`
          .toLowerCase()
          .includes(query);
      })
      .sort((a, b) => {
        const order = (STATUS_ORDER[a.status] ?? 20) - (STATUS_ORDER[b.status] ?? 20);
        return order !== 0 ? order : b.updated_at - a.updated_at;
      });
  }, [tasks, activeFilter, search]);

  const effectiveId = filtered.some((task) => task.id === selectedTaskId)
    ? selectedTaskId
    : filtered[0]?.id ?? null;

  useEffect(() => {
    if (effectiveId && effectiveId !== selectedTaskId) {
      selectTask(effectiveId, { openInspector: false });
    }
  }, [effectiveId, selectedTaskId, selectTask]);

  return (
    <div className="tasks-page">
      <div className="list-toolbar">
        <div className="search-box">
          <Search size={16} aria-hidden="true" />
          <input
            type="search"
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            placeholder="搜索任务标题、描述或 ID…"
            aria-label="搜索任务"
          />
          {search && (
            <button type="button" aria-label="清除任务搜索" onClick={() => setSearch("")}>
              <X size={15} aria-hidden="true" />
            </button>
          )}
        </div>
        <div className="filter-pills" role="group" aria-label="按任务状态筛选">
          {FILTERS.map((item) => (
            <button
              key={item.key}
              type="button"
              className={cx("filter-pill", activeFilter === item.key && "is-active")}
              aria-pressed={activeFilter === item.key}
              onClick={() => navigate("tasks", { status: item.key === "all" ? undefined : item.key })}
            >
              {item.label}
            </button>
          ))}
        </div>
        <span className="list-count" role="status">
          {filtered.length} / {tasks.length} 项
        </span>
      </div>

      <div className="tasks-split">
        <aside className="task-list-pane" aria-label="任务列表">
          <div className="pane-heading">
            <h2>任务清单</h2>
            <button
              type="button"
              className="icon-btn icon-btn--small"
              aria-label="刷新任务列表"
              onClick={() => void refreshDashboard(true)}
            >
              <RefreshCw size={14} aria-hidden="true" />
            </button>
          </div>
          {filtered.length === 0 ? (
            <EmptyState
              icon={Search}
              title={search ? "未找到任务" : "暂无任务"}
              compact
              action={
                search ? (
                  <button type="button" className="btn btn--secondary btn--sm" onClick={() => setSearch("")}>
                    清除搜索
                  </button>
                ) : undefined
              }
            />
          ) : (
            <ul className="task-list">
              {filtered.map((task) => {
                const meta = taskStatusMeta(task.status);
                const selected = effectiveId === task.id;
                return (
                  <li key={task.id}>
                    <button
                      type="button"
                      className={cx("task-row", selected && "is-selected")}
                      aria-pressed={selected}
                      onClick={() => selectTask(task.id, { openInspector: false })}
                    >
                      <span className="task-row__body">
                        <span className="task-row__title">{task.title}</span>
                        <span className="task-row__desc">{task.description}</span>
                        <span className="task-row__meta">
                          <Badge tone={meta.tone}>{meta.label}</Badge>
                          <span>{formatAgo(task.updated_at)}</span>
                        </span>
                      </span>
                    </button>
                  </li>
                );
              })}
            </ul>
          )}
        </aside>

        <section className="task-detail-pane" aria-label="任务详情">
          {filtered.length === 0 ? (
            <EmptyState
              icon={ListChecks}
              title={search ? "未找到任务" : "暂无任务"}
            />
          ) : effectiveId && selectedTaskId === effectiveId ? (
            <TaskDetailView variant="full" />
          ) : (
            <div className="task-detail-loading" role="status" aria-label="正在切换任务">
              <RefreshCw size={18} className="spin" aria-hidden="true" />
              <span>正在打开任务…</span>
            </div>
          )}
        </section>
      </div>
    </div>
  );
}
