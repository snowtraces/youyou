import { useEffect, useMemo, useRef, useState } from "react";
import {
  Bell,
  Brain,
  CalendarClock,
  CheckCheck,
  ChevronDown,
  ChevronRight,
  FolderOpen,
  Inbox,
  LayoutDashboard,
  ListChecks,
  Menu,
  MessageSquare,
  Pin,
  Plus,
  Search,
  Settings,
  ShieldAlert,
  Wrench,
  X,
  type LucideIcon,
} from "lucide-react";
import type { Conversation, Notification, PageKey } from "../api/types";
import { errorMessage, formatAgo, pageMeta, cx } from "../lib/format";
import { resolveNotificationTarget } from "../lib/notification";
import {
  CONVERSATIONS_PAGE_STEP,
  DEFAULT_EXPANDED_WORKSPACES,
  MAX_CONVERSATIONS_PER_WORKSPACE,
  WORKSPACES_PAGE_STEP,
  groupConversationsByWorkspace,
  workspaceDisplayName,
} from "../lib/workspace";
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

interface ConversationSearchResult {
  conversation: Conversation;
  snippet?: string;
}

function makeSnippet(content: string, query: string, radius = 20): string {
  const compact = content.replace(/\s+/g, " ").trim();
  const lower = compact.toLowerCase();
  const needle = query.toLowerCase();
  const idx = lower.indexOf(needle);
  if (idx === -1) return compact.length > radius * 2 ? `${compact.slice(0, radius * 2)}…` : compact;
  const start = Math.max(0, idx - radius);
  const end = Math.min(compact.length, idx + query.length + radius);
  const prefix = start > 0 ? "…" : "";
  const suffix = end < compact.length ? "…" : "";
  return `${prefix}${compact.slice(start, end)}${suffix}`;
}

function renderHighlighted(text: string, query: string) {
  const needle = query.trim();
  if (!needle) return text;
  const lower = text.toLowerCase();
  const qLower = needle.toLowerCase();
  const idx = lower.indexOf(qLower);
  if (idx === -1) return text;
  return (
    <>
      {text.slice(0, idx)}
      <mark className="conv-search-mark">{text.slice(idx, idx + needle.length)}</mark>
      {text.slice(idx + needle.length)}
    </>
  );
}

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
  const [visibleWorkspaces, setVisibleWorkspaces] = useState(DEFAULT_EXPANDED_WORKSPACES);
  const [toggledWorkspaces, setToggledWorkspaces] = useState<Record<string, boolean>>({});
  const [shownPerWorkspace, setShownPerWorkspace] = useState<Record<string, number>>({});
  const [searchOpen, setSearchOpen] = useState(false);
  const [searchQuery, setSearchQuery] = useState("");
  const [contentSnippets, setContentSnippets] = useState<Record<string, string>>({});
  const [searching, setSearching] = useState(false);
  const [searchError, setSearchError] = useState<string | null>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const searchSeqRef = useRef(0);
  const pendingApprovals = snapshot?.approvals?.filter((item) => item.status === "pending").length ?? 0;
  const running = (snapshot?.health.status || "running") === "running";
  const allConversations = useMemo(() => snapshot?.conversations ?? [], [snapshot?.conversations]);
  const workspaceGroups = useMemo(
    () => groupConversationsByWorkspace(allConversations),
    [allConversations],
  );
  const trimmedSearch = searchQuery.trim();
  const isSearchActive = searchOpen && trimmedSearch.length > 0;

  useEffect(() => {
    if (!searchOpen) return;
    window.requestAnimationFrame(() => searchInputRef.current?.focus());
  }, [searchOpen]);

  useEffect(() => {
    if (!searchOpen || !trimmedSearch) {
      searchSeqRef.current += 1;
      setContentSnippets({});
      setSearching(false);
      setSearchError(null);
      return;
    }
    const seq = ++searchSeqRef.current;
    setSearching(true);
    setSearchError(null);
    const timer = window.setTimeout(() => {
      void api
        .SearchMessages(trimmedSearch, 60)
        .then((messages) => {
          if (seq !== searchSeqRef.current) return;
          const snippets: Record<string, string> = {};
          for (const message of messages ?? []) {
            if (!message.conversation_id || message.conversation_id in snippets) continue;
            snippets[message.conversation_id] = makeSnippet(message.content, trimmedSearch);
          }
          setContentSnippets(snippets);
        })
        .catch((error) => {
          if (seq !== searchSeqRef.current) return;
          setContentSnippets({});
          setSearchError(errorMessage(error));
        })
        .finally(() => {
          if (seq === searchSeqRef.current) setSearching(false);
        });
    }, 220);
    return () => {
      window.clearTimeout(timer);
    };
  }, [api, searchOpen, trimmedSearch]);

  const searchResults = useMemo<ConversationSearchResult[]>(() => {
    if (!isSearchActive) return [];
    const needle = trimmedSearch.toLowerCase();
    return allConversations
      .filter((conv) => conv.title.toLowerCase().includes(needle) || conv.id in contentSnippets)
      .sort((a, b) => {
        const aTitle = a.title.toLowerCase().includes(needle) ? 1 : 0;
        const bTitle = b.title.toLowerCase().includes(needle) ? 1 : 0;
        if (aTitle !== bTitle) return bTitle - aTitle;
        return b.updated_at - a.updated_at;
      })
      .map((conversation) => ({
        conversation,
        snippet: contentSnippets[conversation.id],
      }));
  }, [allConversations, contentSnippets, isSearchActive, trimmedSearch]);

  const closeSearch = () => {
    setSearchOpen(false);
    setSearchQuery("");
    setContentSnippets({});
    setSearchError(null);
    setSearching(false);
  };
  const shownWorkspaceGroups = workspaceGroups.slice(0, visibleWorkspaces);
  const remainingWorkspaces = workspaceGroups.length - shownWorkspaceGroups.length;
  const isWorkspaceExpanded = (key: string, index: number) =>
    key in toggledWorkspaces ? toggledWorkspaces[key] : index < DEFAULT_EXPANDED_WORKSPACES;
  const toggleWorkspace = (key: string, index: number) => {
    const expanded = isWorkspaceExpanded(key, index);
    setToggledWorkspaces((prev) => ({ ...prev, [key]: !expanded }));
  };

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
            <div className="sidebar-conv-actions">
              <button
                type="button"
                className={cx("mini-plus", searchOpen && "is-active")}
                aria-label="搜索对话"
                aria-pressed={searchOpen}
                title="搜索标题和会话内容"
                onClick={() => (searchOpen ? closeSearch() : setSearchOpen(true))}
              >
                <Search size={13} aria-hidden="true" />
              </button>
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
          </div>
          {searchOpen && (
            <div className="sidebar-search">
              <Search size={12} className="sidebar-search__icon" aria-hidden="true" />
              <input
                ref={searchInputRef}
                type="search"
                className="sidebar-search__input"
                value={searchQuery}
                onChange={(event) => setSearchQuery(event.target.value)}
                onKeyDown={(event) => {
                  if (event.key === "Escape") closeSearch();
                }}
                placeholder="搜索标题或会话内容…"
                aria-label="搜索标题或会话内容"
              />
              {searchQuery && (
                <button
                  type="button"
                  className="sidebar-search__clear"
                  aria-label="清空搜索"
                  onClick={() => {
                    setSearchQuery("");
                    searchInputRef.current?.focus();
                  }}
                >
                  <X size={12} aria-hidden="true" />
                </button>
              )}
            </div>
          )}
          {isSearchActive ? (
            <div className="conv-list" aria-label="搜索结果">
              {searching && searchResults.length === 0 ? (
                <p className="sidebar-empty">正在搜索…</p>
              ) : searchError && searchResults.length === 0 ? (
                <p className="sidebar-empty">{searchError}</p>
              ) : searchResults.length === 0 ? (
                <p className="sidebar-empty">未找到匹配的对话</p>
              ) : (
                searchResults.map(({ conversation, snippet }) => {
                  const active = route.page === "chat" && activeConversationId === conversation.id;
                  const wsLabel =
                    conversation.workspace_is_default || !conversation.workspace?.trim()
                      ? "默认工作区"
                      : workspaceDisplayName(conversation.workspace);
                  return (
                    <button
                      key={conversation.id}
                      type="button"
                      className={cx("conv-item", active && "is-active")}
                      onClick={() => navigate("chat", { conversationId: conversation.id })}
                      title={conversation.title}
                    >
                      <span className="conv-item__body">
                        <span className="conv-item__title">
                          {renderHighlighted(conversation.title, trimmedSearch)}
                        </span>
                        {snippet && (
                          <span className="conv-item__snippet">
                            {renderHighlighted(snippet, trimmedSearch)}
                          </span>
                        )}
                        <span className="conv-item__meta">
                          {wsLabel} · {conversation.message_count} 条 · {formatAgo(conversation.updated_at)}
                        </span>
                      </span>
                      {conversation.pinned && <Pin size={11} className="conv-pin" aria-label="已置顶" />}
                    </button>
                  );
                })
              )}
              {searching && searchResults.length > 0 && (
                <p className="sidebar-search__status">正在匹配会话内容…</p>
              )}
            </div>
          ) : workspaceGroups.length === 0 ? (
            <p className="sidebar-empty">暂无对话</p>
          ) : (
            <div className="conv-list">
              {shownWorkspaceGroups.map((group, index) => {
                const expanded = isWorkspaceExpanded(group.key, index);
                const shownCount = shownPerWorkspace[group.key] ?? MAX_CONVERSATIONS_PER_WORKSPACE;
                const visibleConversations = group.conversations.slice(0, shownCount);
                const remainingConversations = group.totalCount - visibleConversations.length;
                return (
                  <div key={group.key} className="sidebar-ws-group">
                    <button
                      type="button"
                      className={cx("sidebar-ws-header", expanded && "is-expanded")}
                      aria-expanded={expanded}
                      onClick={() => toggleWorkspace(group.key, index)}
                      title={group.path || "默认工作区"}
                    >
                      <span className="sidebar-ws-chevron" aria-hidden="true">
                        {expanded ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
                      </span>
                      <FolderOpen size={12} className="sidebar-ws-icon" aria-hidden="true" />
                      <span className="sidebar-ws-name">{group.name}</span>
                      <span className="sidebar-ws-count">{group.totalCount}</span>
                    </button>
                    {expanded && (
                      <div className="sidebar-ws-items">
                        {visibleConversations.map((conversation) => {
                          const active = route.page === "chat" && activeConversationId === conversation.id;
                          return (
                            <button
                              key={conversation.id}
                              type="button"
                              className={cx("conv-item sidebar-ws-item", active && "is-active")}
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
                        {remainingConversations > 0 && (
                          <button
                            type="button"
                            className="sidebar-ws-more"
                            onClick={() =>
                              setShownPerWorkspace((prev) => ({
                                ...prev,
                                [group.key]: shownCount + CONVERSATIONS_PAGE_STEP,
                              }))
                            }
                          >
                            查看更多（+{Math.min(CONVERSATIONS_PAGE_STEP, remainingConversations)}，剩 {remainingConversations} 条）
                          </button>
                        )}
                      </div>
                    )}
                  </div>
                );
              })}
              {remainingWorkspaces > 0 && (
                <button
                  type="button"
                  className="all-conversations"
                  onClick={() => setVisibleWorkspaces((prev) => prev + WORKSPACES_PAGE_STEP)}
                >
                  查看后续 {Math.min(WORKSPACES_PAGE_STEP, remainingWorkspaces)} 个工作区（剩 {remainingWorkspaces} 个）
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
