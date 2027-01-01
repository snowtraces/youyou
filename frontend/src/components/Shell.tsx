import { useEffect, useRef, useState } from "react";
import {
  Bell,
  Brain,
  CalendarClock,
  CheckCheck,
  Inbox,
  LayoutDashboard,
  ListChecks,
  Menu,
  MessageSquare,
  Pin,
  Plus,
  Settings,
  ShieldAlert,
  Wrench,
  X,
  type LucideIcon,
} from "lucide-react";
import type { Notification, PageKey } from "../api/types";
import { errorMessage, formatAgo, pageMeta, cx } from "../lib/format";
import { resolveNotificationTarget } from "../lib/notification";
import { useAppStore } from "../store/AppStore";

const NAV_ITEMS: Array<{ page: PageKey; label: string; icon: LucideIcon }> = [
  { page: "dashboard", label: "工作台", icon: LayoutDashboard },
  { page: "chat", label: "对话", icon: MessageSquare },
  { page: "tasks", label: "任务", icon: ListChecks },
  { page: "schedules", label: "定时任务", icon: CalendarClock },
  { page: "memories", label: "记忆", icon: Brain },
  { page: "tools", label: "工具", icon: Wrench },
  { page: "settings", label: "设置", icon: Settings },
];

export function BrandMark({ size = 28 }: { size?: number }) {
  return (
    <span className="brand-mark" style={{ width: size, height: size }} aria-hidden="true">
      <img src="/brand-logo.png" alt="" width={size} height={size} draggable={false} />
    </span>
  );
}

export function Sidebar() {
  const {
    api,
    snapshot,
    route,
    navigate,
    activeConversationId,
    navOpen,
    setNavOpen,
    refreshDashboard,
    toast,
    isMock,
  } = useAppStore();
  const [creating, setCreating] = useState(false);
  const pendingApprovals = snapshot?.approvals?.filter((item) => item.status === "pending").length ?? 0;
  const running = (snapshot?.health.status || "running") === "running";
  const conversations = [...(snapshot?.conversations ?? [])]
    .sort((a, b) => b.updated_at - a.updated_at)
    .slice(0, 6);

  const createConversation = async () => {
    if (creating) return;
    setCreating(true);
    try {
      const conversation = await api.CreateConversation("");
      if (!conversation) throw new Error("新建对话失败，请稍后重试。");
      await refreshDashboard(true);
      navigate("chat", { conversationId: conversation.id });
      toast("success", "已创建新对话");
    } catch (error) {
      toast("error", errorMessage(error));
    } finally {
      setCreating(false);
    }
  };

  return (
    <aside className={cx("sidebar", navOpen && "mobile-open")} aria-label="主导航与对话">
      <button type="button" className="brand" onClick={() => navigate("dashboard")} aria-label="呦呦，返回工作台">
        <BrandMark size={28} />
        <span className="brand-text">
          <strong>呦呦</strong>
        </span>
      </button>

      <div className="sidebar-body">
        <nav className="nav" aria-label="主要页面">
          {NAV_ITEMS.map((item) => {
            const Icon = item.icon;
            const active = route.page === item.page;
            return (
              <button
                key={item.page}
                type="button"
                className={cx("nav-item", active && "is-active")}
                aria-current={active ? "page" : undefined}
                aria-label={
                  item.page === "tasks" && pendingApprovals > 0
                    ? `任务，${pendingApprovals} 项待审批`
                    : item.label
                }
                onClick={() => navigate(item.page)}
              >
                <Icon size={15} strokeWidth={1.8} />
                <span className="nav-label">{item.label}</span>
                {item.page === "tasks" && pendingApprovals > 0 && (
                  <span className="nav-badge" aria-hidden="true">
                    {pendingApprovals}
                  </span>
                )}
              </button>
            );
          })}
        </nav>

        <section className="sidebar-conversations" aria-label="最近对话">
          <div className="sidebar-conv-head">
            <span className="sidebar-label">最近对话</span>
            <button
              type="button"
              className="mini-plus"
              aria-label="新建对话"
              title="新建对话"
              onClick={() => void createConversation()}
              disabled={creating}
            >
              <Plus size={13} aria-hidden="true" />
            </button>
          </div>
          {conversations.length === 0 ? (
            <p className="sidebar-empty">暂无对话</p>
          ) : (
            <div className="conv-list">
              {conversations.map((conversation) => {
                const active = route.page === "chat" && activeConversationId === conversation.id;
                return (
                  <button
                    key={conversation.id}
                    type="button"
                    className={cx("conv-item", active && "is-active")}
                    onClick={() => navigate("chat", { conversationId: conversation.id })}
                    title={conversation.title}
                  >
                    <span className="conv-item__body">
                      <span className="conv-item__title">{conversation.title}</span>
                      <span className="conv-item__meta">
                        {conversation.message_count} 条 · {formatAgo(conversation.updated_at)}
                      </span>
                    </span>
                    {conversation.pinned && <Pin size={11} className="conv-pin" aria-label="已置顶" />}
                  </button>
                );
              })}
              {(snapshot?.conversations?.length ?? 0) > 6 && (
                <button type="button" className="all-conversations" onClick={() => navigate("chat")}>
                  查看全部 {snapshot?.conversations?.length} 个对话
                </button>
              )}
            </div>
          )}
        </section>
      </div>

      <footer className="sidebar-footer">
        <div className="sidebar-local" title="YOUYOU 本地服务">
          <span className={cx("status-dot", !running && "is-idle")} aria-hidden="true" />
          <span className="sidebar-local__text">
            <strong>{running ? "本地运行中" : snapshot?.health.status || "本地服务"}</strong>
          </span>
          {isMock && <span className="demo-tag">演示</span>}
          {snapshot?.health.version && <span className="sidebar-version">v{snapshot.health.version}</span>}
        </div>
      </footer>
      <button
        type="button"
        className="sidebar-mobile-close"
        aria-label="关闭导航"
        onClick={() => setNavOpen(false)}
      >
        <X size={16} aria-hidden="true" />
      </button>
    </aside>
  );
}

export function Topbar({ onMenu }: { onMenu: () => void }) {
  const {
    api,
    snapshot,
    route,
    navigate,
    setInspectorOpen,
    markNotificationRead,
    refreshDashboard,
    toast,
    isMock,
  } = useAppStore();
  const meta = pageMeta(route.page);
  const [notificationsOpen, setNotificationsOpen] = useState(false);
  const [opening, setOpening] = useState(false);
  const [notifications, setNotifications] = useState<Notification[]>([]);
  const panelRef = useRef<HTMLDivElement>(null);
  const bellRef = useRef<HTMLButtonElement>(null);
  const pending = snapshot?.approvals?.filter((item) => item.status === "pending").length ?? 0;
  const unread = snapshot?.notifications?.filter((item) => !item.read).length ?? 0;
  const list = snapshot?.notifications ?? [];
  const showInspector = route.page === "dashboard" || route.page === "chat";
  const running = (snapshot?.health.status || "running") === "running";

  useEffect(() => {
    if (!notificationsOpen) return;
    const panel = panelRef.current;
    const timer = window.setTimeout(() => panel?.focus(), 30);
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setNotificationsOpen(false);
        bellRef.current?.focus();
      }
    };
    const onPointerDown = (event: PointerEvent) => {
      const target = event.target as Node | null;
      if (target && (panelRef.current?.contains(target) || bellRef.current?.contains(target))) return;
      setNotificationsOpen(false);
    };
    document.addEventListener("keydown", onKeyDown);
    document.addEventListener("pointerdown", onPointerDown);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("pointerdown", onPointerDown);
    };
  }, [notificationsOpen]);

  const openNotifications = async () => {
    if (notificationsOpen) {
      setNotificationsOpen(false);
      return;
    }
    setNotificationsOpen(true);
    setOpening(true);
    try {
      const fresh = await api.ListNotifications(50);
      setNotifications(fresh ?? []);
    } catch (error) {
      setNotifications(list);
      toast("error", errorMessage(error));
    } finally {
      setOpening(false);
    }
  };

  const onNotificationClick = async (notification: Notification) => {
    if (!notification.read) {
      const ok = await markNotificationRead(notification.id);
      if (!ok) return;
    }
    setNotificationsOpen(false);
    if (!notification.task_id) return;
    let task = snapshot?.tasks?.find((item) => item.id === notification.task_id);
    if (!task) {
      try {
        const detail = await api.GetTaskDetail(notification.task_id);
        task = detail?.task;
      } catch {
        // Fall back to the tasks page with task_id when detail lookup fails.
      }
    }
    const target = resolveNotificationTarget({
      taskId: notification.task_id,
      taskSource: task?.source,
      taskType: task?.task_type,
      conversationId: task?.conversation_id,
    });
    if (target) {
      navigate(target.page, target.params);
      await refreshDashboard(true);
    }
  };

  return (
    <header className="topbar">
      <div className="topbar__left">
        <button type="button" className="icon-btn menu-btn" aria-label="切换导航" onClick={onMenu}>
          <Menu size={16} aria-hidden="true" />
        </button>
        <div className="page-heading">
          <h1>{meta.title}</h1>
        </div>
      </div>
      <div className="topbar__right">
        {!running && (
          <span className="local-pill" title="YOUYOU 本地服务">
            <span className="status-dot is-idle" aria-hidden="true" />
            <span>{snapshot?.health.status || "离线"}</span>
            {isMock && <em>演示</em>}
          </span>
        )}
        {pending > 0 && route.page !== "tasks" && <button
          type="button"
          className={cx("approval-pill", pending > 0 && "has-pending")}
          aria-label={`待审批 ${pending} 项，前往任务页查看`}
          onClick={() => navigate("tasks", { status: "WAITING_APPROVAL" })}
        >
          <ShieldAlert size={13} aria-hidden="true" />
          <span>待审批</span>
          <strong>{pending}</strong>
        </button>}
        {showInspector && (
          <button
            type="button"
            className="inspector-toggle icon-btn"
            aria-label="打开任务巡检"
            title="任务巡检"
            onClick={() => setInspectorOpen(true)}
          >
            <ListChecks size={15} aria-hidden="true" />
          </button>
        )}
        <button
          ref={bellRef}
          type="button"
          className="icon-btn bell-btn"
          aria-label={`通知，${unread} 条未读`}
          aria-haspopup="dialog"
          aria-expanded={notificationsOpen}
          onClick={() => void openNotifications()}
        >
          <Bell size={16} aria-hidden="true" />
          {unread > 0 && <span className="bell-dot" aria-hidden="true">{unread > 9 ? "9+" : unread}</span>}
        </button>
      </div>

      {notificationsOpen && (
        <div ref={panelRef} className="notification-panel" role="dialog" aria-label="通知中心" tabIndex={-1}>
          <header className="notification-panel__head">
            <h2>通知</h2>
            <button
              type="button"
              className="icon-btn"
              aria-label="关闭通知中心"
              onClick={() => {
                setNotificationsOpen(false);
                bellRef.current?.focus();
              }}
            >
              <X size={17} aria-hidden="true" />
            </button>
          </header>
          {opening ? (
            <p className="notification-panel__loading" role="status">加载中…</p>
          ) : notifications.length === 0 ? (
            <div className="notification-empty">
              <Inbox size={24} aria-hidden="true" />
              <p>暂无通知</p>
            </div>
          ) : (
            <ul className="notification-list">
              {notifications.slice(0, 20).map((notification) => {
                const task = notification.task_id
                  ? snapshot?.tasks?.find((item) => item.id === notification.task_id)
                  : undefined;
                const target = resolveNotificationTarget({
                  taskId: notification.task_id,
                  taskSource: task?.source,
                  taskType: task?.task_type,
                  conversationId: task?.conversation_id,
                });
                return (
                <li key={notification.id}>
                  <button
                    type="button"
                    className={cx("notification-item", !notification.read && "is-unread")}
                    onClick={() => void onNotificationClick(notification)}
                    aria-label={`${notification.title}${notification.read ? "" : "，未读"}${target ? `，点击${target.label}` : ""}`}
                  >
                    <span className="notification-item__dot" aria-hidden="true" />
                    <span className="notification-item__body">
                      <strong>{notification.title}</strong>
                      <span>{notification.body}</span>
                      <small>
                        {formatAgo(notification.created_at)}
                        {target ? ` · ${target.label}` : ""}
                      </small>
                    </span>
                    {!notification.read ? (
                      <span className="notification-unread-mark" aria-hidden="true" />
                    ) : (
                      <CheckCheck size={14} className="notification-read-icon" aria-hidden="true" />
                    )}
                  </button>
                </li>
                );
              })}
            </ul>
          )}
        </div>
      )}
    </header>
  );
}
