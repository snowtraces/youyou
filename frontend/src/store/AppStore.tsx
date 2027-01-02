import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { api as defaultApi, isMockMode, type YouyouClient } from "../api/client";
import type {
  AppSettings,
  YouyouEvent,
  Memory,
  Message,
  Notification,
  PageKey,
  SendMessageResult,
  SettingsTab,
  TaskDetail,
} from "../api/types";
import { ACTIVE_TASK_STATUSES } from "../api/types";
import { errorMessage } from "../lib/format";
import { resolveNotificationTarget } from "../lib/notification";

export type Theme = "light" | "dark";
export type ToastKind = "success" | "error" | "info";

export interface ToastItem {
  id: number;
  kind: ToastKind;
  message: string;
  title?: string;
}

export interface RouteState {
  page: PageKey;
  conversationId?: string;
  taskId?: string;
  status?: string;
  settingsTab?: SettingsTab;
}

const VALID_PAGES: PageKey[] = ["dashboard", "chat", "tasks", "schedules", "settings"];
const VALID_SETTINGS_TABS: SettingsTab[] = ["models", "security", "network", "voice", "memories", "tools", "appearance", "about"];
const THEME_KEY = "youyou-theme";

function readHashRoute(): RouteState {
  const raw = window.location.hash.replace(/^#\/?/, "");
  const [rawPage, rawQuery = ""] = raw.split("?");
  const params = new URLSearchParams(rawQuery);
  const isLegacySettingsPage = rawPage === "memories" || rawPage === "tools";
  const page = isLegacySettingsPage
    ? "settings"
    : (VALID_PAGES as string[]).includes(rawPage)
      ? (rawPage as PageKey)
      : "dashboard";
  const settingsTabRaw = isLegacySettingsPage ? rawPage : params.get("tab");
  return {
    page,
    conversationId: params.get("conversation") || undefined,
    taskId: params.get("task") || undefined,
    status: params.get("status") || undefined,
    settingsTab: (VALID_SETTINGS_TABS as string[]).includes(settingsTabRaw || "")
      ? (settingsTabRaw as SettingsTab)
      : undefined,
  };
}

function routeToHash(route: RouteState): string {
  const params = new URLSearchParams();
  if (route.conversationId) params.set("conversation", route.conversationId);
  if (route.taskId) params.set("task", route.taskId);
  if (route.status) params.set("status", route.status);
  if (route.settingsTab) params.set("tab", route.settingsTab);
  const query = params.toString();
  return `#/${route.page}${query ? `?${query}` : ""}`;
}

function storedTheme(): Theme | null {
  try {
    const value = window.localStorage.getItem(THEME_KEY);
    if (value === "dark" || value === "light") return value;
    return null;
  } catch {
    return null;
  }
}

function isAsyncEventCandidate(type: string): boolean {
  return (
    type.startsWith("task.") ||
    type.startsWith("approval.") ||
    type.startsWith("message.") ||
    type.startsWith("conversation.") ||
    type.startsWith("notification.") ||
    type.startsWith("schedule.") ||
    type.startsWith("memory.") ||
    type.startsWith("model.") ||
    type.startsWith("tool.") ||
    type === "settings.updated"
  );
}

export interface StreamingMessage {
  taskId: string;
  conversationId: string;
  content: string;
  updatedAt: number;
}

export interface AppStoreValue {
  api: YouyouClient;
  isMock: boolean;
  snapshot: import("../api/types").DashboardSnapshot | null;
  loading: boolean;
  loadError: string | null;
  refreshDashboard: (silent?: boolean) => Promise<void>;
  settings: AppSettings | null;
  saveSettings: (input: AppSettings) => Promise<AppSettings>;
  theme: Theme;
  changeTheme: (next: Theme, syncSettings?: boolean) => void;
  route: RouteState;
  navigate: (page: PageKey, params?: Partial<Omit<RouteState, "page">>, options?: { replace?: boolean }) => void;
  selectTask: (taskId: string, options?: { openInspector?: boolean }) => void;
  activeConversationId: string | null;
  messages: Message[];
  streamingMessages: Record<string, StreamingMessage>;
  messagesFor: string | null;
  messagesLoading: boolean;
  messagesError: string | null;
  refreshMessages: (conversationId: string, silent?: boolean) => Promise<void>;
  appendMessage: (message: Message) => void;
  recordSentMessage: (result: SendMessageResult) => void;
  taskDetail: TaskDetail | null;
  taskLoading: boolean;
  taskError: string | null;
  selectedTaskId: string | null;
  refreshTaskDetail: (taskId: string, silent?: boolean) => Promise<void>;
  inspectorOpen: boolean;
  setInspectorOpen: (open: boolean) => void;
  markNotificationRead: (id: string) => Promise<boolean>;
  toast: (kind: ToastKind, message: string, title?: string) => void;
  toasts: ToastItem[];
  dismissToast: (id: number) => void;
  navOpen: boolean;
  setNavOpen: (open: boolean) => void;
  sidebarCollapsed: boolean;
  setSidebarCollapsed: (value: boolean | ((prev: boolean) => boolean)) => void;
}

const AppStoreContext = createContext<AppStoreValue | null>(null);

export function AppStoreProvider({
  children,
  client = defaultApi,
}: {
  children: ReactNode;
  /** Injectable for tests; production always uses the selected real/mock client. */
  client?: YouyouClient;
}) {
  const api = client;
  const isMock = api.kind === "mock" || isMockMode;
  const [snapshot, setSnapshot] = useState<import("../api/types").DashboardSnapshot | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [settings, setSettings] = useState<AppSettings | null>(null);
  const [route, setRoute] = useState<RouteState>(() => readHashRoute());
  const [theme, setTheme] = useState<Theme>(() => storedTheme() ?? "light");
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const [messages, setMessages] = useState<Message[]>([]);
  const [streamingMessages, setStreamingMessages] = useState<Record<string, StreamingMessage>>({});
  const [messagesFor, setMessagesFor] = useState<string | null>(null);
  const [messagesLoading, setMessagesLoading] = useState(false);
  const [messagesError, setMessagesError] = useState<string | null>(null);
  const [taskDetail, setTaskDetail] = useState<TaskDetail | null>(null);
  const [taskLoading, setTaskLoading] = useState(false);
  const [taskError, setTaskError] = useState<string | null>(null);
  const [inspectorOpen, setInspectorOpen] = useState(
    () => typeof window !== "undefined" && window.innerWidth >= 1400,
  );
  const [navOpen, setNavOpen] = useState(false);
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false);

  const snapshotRef = useRef(snapshot);
  snapshotRef.current = snapshot;
  const settingsRef = useRef(settings);
  settingsRef.current = settings;
  const routeRef = useRef(route);
  routeRef.current = route;
  const messagesForRef = useRef(messagesFor);
  messagesForRef.current = messagesFor;
  const persistedThemeRef = useRef<Theme | null>(storedTheme());
  const dashboardRequestRef = useRef(0);
  const messageRequestRef = useRef(0);
  const taskRequestRef = useRef(0);
  const toastSequenceRef = useRef(0);
  const toastTimersRef = useRef<number[]>([]);
  const refreshTimerRef = useRef<number | null>(null);
  const pendingRefreshRef = useRef({ messages: false });
  const refreshFnsRef = useRef<{
    dashboard: (silent?: boolean) => Promise<void>;
    messages: (id: string, silent?: boolean) => Promise<void>;
    task: (id: string, silent?: boolean) => Promise<void>;
  } | null>(null);

  const toast = useCallback((kind: ToastKind, message: string, title?: string) => {
    const id = ++toastSequenceRef.current;
    setToasts((prev) => [...prev.slice(-3), { id, kind, message, title }]);
    const timer = window.setTimeout(() => {
      setToasts((prev) => prev.filter((item) => item.id !== id));
      toastTimersRef.current = toastTimersRef.current.filter((item) => item !== timer);
    }, kind === "error" ? 6200 : 4400);
    toastTimersRef.current.push(timer);
  }, []);

  const dismissToast = useCallback((id: number) => {
    setToasts((prev) => prev.filter((item) => item.id !== id));
  }, []);

  useEffect(() => {
    return () => {
      for (const timer of toastTimersRef.current) window.clearTimeout(timer);
      if (refreshTimerRef.current != null) window.clearTimeout(refreshTimerRef.current);
    };
  }, []);

  const refreshDashboard = useCallback(
    async (silent = false) => {
      const request = ++dashboardRequestRef.current;
      if (!silent) setLoading(true);
      try {
        const next = await api.Dashboard();
        if (request !== dashboardRequestRef.current) return;
        if (!next) throw new Error("本地服务没有返回工作台数据。");
        setSnapshot(next);
        setLoadError(null);
        if (next.settings) {
          setSettings(next.settings);
          if (!persistedThemeRef.current && (next.settings.theme === "dark" || next.settings.theme === "light")) {
            setTheme(next.settings.theme);
          }
        }
      } catch (error) {
        if (request !== dashboardRequestRef.current) return;
        const message = errorMessage(error);
        if (!silent || !snapshotRef.current) setLoadError(message);
        if (silent) toast("error", "后台刷新失败，当前显示的数据可能不是最新。");
      } finally {
        if (request === dashboardRequestRef.current) setLoading(false);
      }
    },
    [api, toast],
  );

  const refreshTaskDetail = useCallback(
    async (taskId: string, silent = false) => {
      const request = ++taskRequestRef.current;
      if (!silent) {
        setTaskLoading(true);
        setTaskError(null);
      }
      try {
        const next = await api.GetTaskDetail(taskId);
        if (request !== taskRequestRef.current) return;
        if (!next) throw new Error("任务不存在或已被删除。");
        setTaskDetail(next);
        setTaskError(null);
      } catch (error) {
        if (request !== taskRequestRef.current) return;
        if (!silent) {
          setTaskDetail(null);
          setTaskError(errorMessage(error));
        }
      } finally {
        if (request === taskRequestRef.current) setTaskLoading(false);
      }
    },
    [api],
  );

  const refreshMessages = useCallback(
    async (conversationId: string, silent = false) => {
      const request = ++messageRequestRef.current;
      if (!silent) {
        setMessagesLoading(true);
        setMessagesError(null);
      }
      try {
        const list = await api.ListMessages(conversationId, 300);
        if (request !== messageRequestRef.current) return;
        if (messagesForRef.current !== conversationId) return;
        setMessages(list ?? []);
        setMessagesError(null);
      } catch (error) {
        if (request !== messageRequestRef.current) return;
        if (!silent) {
          setMessages([]);
          setMessagesError(errorMessage(error));
        }
      } finally {
        if (request === messageRequestRef.current) setMessagesLoading(false);
      }
    },
    [api],
  );

  useEffect(() => {
    void refreshDashboard(false);
  }, [refreshDashboard]);

  useEffect(() => {
    applyDocumentTheme(theme);
  }, [theme]);

  useEffect(() => {
    const onHashChange = () => {
      setRoute(readHashRoute());
      setNavOpen(false);
    };
    window.addEventListener("hashchange", onHashChange);
    window.addEventListener("popstate", onHashChange);
    return () => {
      window.removeEventListener("hashchange", onHashChange);
      window.removeEventListener("popstate", onHashChange);
    };
  }, []);

  const navigate = useCallback(
    (page: PageKey, params: Partial<Omit<RouteState, "page">> = {}, options?: { replace?: boolean }) => {
      const next: RouteState = { page, ...params };
      const hash = routeToHash(next);
      routeRef.current = next;
      setRoute(next);
      setNavOpen(false);
      const url = `${window.location.pathname}${window.location.search}${hash}`;
      if (options?.replace) {
        window.history.replaceState(null, "", url);
      } else if (window.location.hash !== hash) {
        window.location.hash = hash;
      }
    },
    [],
  );

  const conversations = useMemo(() => snapshot?.conversations ?? [], [snapshot]);
  const tasks = useMemo(() => snapshot?.tasks ?? [], [snapshot]);
  const activeConversationId = route.page === "chat" ? route.conversationId ?? conversations[0]?.id ?? null : null;
  const activeConversationIdRef = useRef(activeConversationId);
  activeConversationIdRef.current = activeConversationId;

  // A sensible task to inspect when the user has not explicitly selected one.
  const fallbackTaskId = useMemo(() => {
    if (!["dashboard", "chat", "tasks"].includes(route.page) || tasks.length === 0) return undefined;
    if (route.page === "chat") {
      const inConversation = tasks.filter((task) => task.conversation_id === activeConversationId);
      const running = inConversation.find((task) => ACTIVE_TASK_STATUSES.has(task.status));
      return (running ?? inConversation[0] ?? tasks.find((task) => ACTIVE_TASK_STATUSES.has(task.status)) ?? tasks[0])?.id;
    }
    const active = tasks.find((task) => ACTIVE_TASK_STATUSES.has(task.status));
    return (active ?? tasks[0])?.id;
  }, [route.page, tasks, activeConversationId]);
  const selectedTaskId = route.taskId ?? fallbackTaskId ?? null;
  const selectedTaskIdRef = useRef(selectedTaskId);
  selectedTaskIdRef.current = selectedTaskId;

  // Load messages when the active chat or route changes.
  useEffect(() => {
    if (route.page !== "chat" || !activeConversationId) {
      messageRequestRef.current += 1;
      setMessages([]);
      setMessagesFor(null);
      setMessagesError(null);
      setMessagesLoading(false);
      return;
    }
    if (messagesForRef.current === activeConversationId) return;
    messageRequestRef.current += 1;
    messagesForRef.current = activeConversationId;
    setMessages([]);
    setMessagesFor(activeConversationId);
    setMessagesError(null);
    void refreshMessages(activeConversationId, false);
  }, [route.page, activeConversationId, refreshMessages]);

  // Load task detail whenever the selected task changes.
  useEffect(() => {
    if (!selectedTaskId) {
      taskRequestRef.current += 1;
      setTaskDetail(null);
      setTaskError(null);
      setTaskLoading(false);
      return;
    }
    setTaskLoading(true);
    setTaskError(null);
    void refreshTaskDetail(selectedTaskId, false);
  }, [selectedTaskId, refreshTaskDetail]);

  refreshFnsRef.current = {
    dashboard: refreshDashboard,
    messages: refreshMessages,
    task: refreshTaskDetail,
  };

  const selectTask = useCallback((taskId: string, options?: { openInspector?: boolean }) => {
    const next: RouteState = { ...routeRef.current, taskId };
    const hash = routeToHash(next);
    routeRef.current = next;
    setRoute(next);
    if (options?.openInspector !== false) setInspectorOpen(true);
    setNavOpen(false);
    const url = `${window.location.pathname}${window.location.search}${hash}`;
    window.history.pushState(null, "", url);
  }, []);

  const markNotificationRead = useCallback(
    async (id: string): Promise<boolean> => {
      try {
        await api.MarkNotificationRead(id);
        setSnapshot((prev) => {
          if (!prev) return prev;
          const update = (item: Notification) => (item.id === id ? { ...item, read: true } : item);
          return {
            ...prev,
            notifications: prev.notifications ? prev.notifications.map(update) : prev.notifications,
          };
        });
        return true;
      } catch (error) {
        toast("error", errorMessage(error));
        return false;
      }
    },
    [api, toast],
  );

  const changeTheme = useCallback(
    (next: Theme, syncSettings = true) => {
      persistedThemeRef.current = next;
      try {
        window.localStorage.setItem(THEME_KEY, next);
      } catch {
        // Theme still applies for this session when storage is unavailable.
      }
      setTheme(next);
      applyDocumentTheme(next);
      setSettings((prev) => (prev ? { ...prev, theme: next } : prev));
      if (syncSettings && settingsRef.current) {
        const payload: AppSettings = { ...settingsRef.current, theme: next };
        void api
          .SaveSettings(payload)
          .then((saved) => {
            if (saved) {
              setSettings(saved);
              void refreshDashboard(true);
            }
          })
          .catch(() => {
            // Local theme persists even if syncing the backend setting fails.
          });
      }
    },
    [api, refreshDashboard],
  );

  const saveSettings = useCallback(
    async (input: AppSettings): Promise<AppSettings> => {
      try {
        const saved = await api.SaveSettings(input);
        if (!saved) throw new Error("设置保存失败，请稍后重试。");
        setSettings(saved);
        await refreshDashboard(true);
        toast("success", "设置已保存");
        return saved;
      } catch (error) {
        const message = errorMessage(error);
        toast("error", message);
        throw new Error(message);
      }
    },
    [api, refreshDashboard, toast],
  );

  const appendMessage = useCallback((message: Message) => {
    if (message.conversation_id !== activeConversationIdRef.current) return;
    setMessages((prev) => {
      if (prev.some((item) => item.id === message.id)) return prev;
      return [...prev, message].sort((a, b) => a.created_at - b.created_at);
    });
  }, []);

  const recordSentMessage = useCallback(
    (result: SendMessageResult) => {
      appendMessage(result.user_message);
      if (result.task?.id) {
        const next: RouteState = {
          ...routeRef.current,
          conversationId: result.user_message.conversation_id,
          taskId: result.task.id,
        };
        const hash = routeToHash(next);
        routeRef.current = next;
        selectedTaskIdRef.current = result.task.id;
        setRoute(next);
        const url = `${window.location.pathname}${window.location.search}${hash}`;
        window.history.replaceState(null, "", url);
      }
    },
    [appendMessage],
  );

  // One subscription drives throttled refreshes and notification toasts.
  useEffect(() => {
    const off = api.subscribe((event: YouyouEvent) => {
      const type = event.type || "";
      if (!type || type.startsWith("voice.")) return;
      if (type === "notification.created") {
        const notice = extractNotification(event);
        if (notice) {
          toast(notice.kind === "error" ? "error" : notice.kind === "success" ? "success" : "info", notice.body, notice.title);
        }
      }
      if (type === "notification.clicked") {
        const id = typeof event.payload?.id === "string" ? event.payload.id : "";
        const taskId = typeof event.payload?.task_id === "string" ? event.payload.task_id : event.task_id || "";
        const taskSource = typeof event.payload?.task_source === "string" ? event.payload.task_source : "";
        const taskType = typeof event.payload?.task_type === "string" ? event.payload.task_type : "";
        const conversationId =
          typeof event.payload?.conversation_id === "string" ? event.payload.conversation_id : event.session_id || "";
        if (id) {
          setSnapshot((prev) => {
            if (!prev?.notifications) return prev;
            return {
              ...prev,
              notifications: prev.notifications.map((item) => (item.id === id ? { ...item, read: true } : item)),
            };
          });
        }
        const target = resolveNotificationTarget({ taskId, taskSource, taskType, conversationId });
        if (target) {
          navigate(target.page, target.params);
        }
        return;
      }
      if (!isAsyncEventCandidate(type)) return;

      if (type === "message.stream") {
        const taskId = typeof event.payload?.task_id === "string" ? event.payload.task_id : event.task_id || "";
        const conversationId =
          typeof event.payload?.conversation_id === "string" ? event.payload.conversation_id : event.session_id || "";
        const delta = typeof event.payload?.delta === "string" ? event.payload.delta : "";
        const reset = event.payload?.reset === true;
        const done = event.payload?.done === true;
        if (!taskId) return;
        setStreamingMessages((prev) => {
          if (done || reset) {
            if (!prev[taskId]) return prev;
            const next = { ...prev };
            delete next[taskId];
            return next;
          }
          if (!delta) return prev;
          const existing = prev[taskId];
          return {
            ...prev,
            [taskId]: {
              taskId,
              conversationId: conversationId || existing?.conversationId || "",
              content: (existing?.content ?? "") + delta,
              updatedAt: event.timestamp || Date.now(),
            },
          };
        });
        return;
      }

      if (type === "message.created" || type === "message.updated") {
        const message = extractMessage(event);
        const active = activeConversationIdRef.current;
        if (message && message.role === "assistant" && message.task_id) {
          setStreamingMessages((prev) => {
            if (!prev[message.task_id!]) return prev;
            const next = { ...prev };
            delete next[message.task_id!];
            return next;
          });
          if (active && message.conversation_id === active) {
            appendMessage(message);
          }
        }
        if (active && (event.session_id === active || message?.conversation_id === active)) {
          pendingRefreshRef.current.messages = true;
        }
      }
      // For live progress of the currently inspected task, append an optimistic
      // event immediately so retries/network/script updates appear without
      // waiting for the throttled round-trip to SQLite.
      if (
        (type === "task.progress" ||
          type === "task.retrying" ||
          type === "task.repairing" ||
          type === "task.continuing" ||
          type === "task.finalizing") &&
        event.task_id &&
        event.task_id === selectedTaskIdRef.current
      ) {
        setTaskDetail((prev) => {
          if (!prev || prev.task.id !== event.task_id) return prev;
          const existing = prev.events ?? [];
          if (existing.some((item) => item.id === event.id)) return prev;
          return {
            ...prev,
            events: [
              ...existing,
              {
                id: event.id,
                task_id: event.task_id,
                type,
                payload: (event.payload ?? {}) as Record<string, unknown>,
                created_at: event.timestamp || Date.now(),
              },
            ],
          };
        });
      }
      if (refreshTimerRef.current != null) return;
      refreshTimerRef.current = window.setTimeout(() => {
        refreshTimerRef.current = null;
        const pendingMessages = pendingRefreshRef.current.messages;
        pendingRefreshRef.current = { messages: false };
        void refreshFnsRef.current?.dashboard(true);
        const active = activeConversationIdRef.current;
        if (pendingMessages && active) void refreshFnsRef.current?.messages(active, true);
        const selected = selectedTaskIdRef.current;
        if (selected) void refreshFnsRef.current?.task(selected, true);
      }, 200);
    });
    return () => {
      off();
      if (refreshTimerRef.current != null) {
        window.clearTimeout(refreshTimerRef.current);
        refreshTimerRef.current = null;
      }
    };
  }, [api, toast, appendMessage]);

  const value = useMemo<AppStoreValue>(
    () => ({
      api,
      isMock,
      snapshot,
      loading,
      loadError,
      refreshDashboard,
      settings,
      saveSettings,
      theme,
      changeTheme,
      route,
      navigate,
      selectTask,
      activeConversationId,
      messages,
      streamingMessages,
      messagesFor,
      messagesLoading,
      messagesError,
      refreshMessages,
      appendMessage,
      recordSentMessage,
      taskDetail,
      taskLoading,
      taskError,
      selectedTaskId,
      refreshTaskDetail,
      inspectorOpen,
      setInspectorOpen,
      markNotificationRead,
      toast,
      toasts,
      dismissToast,
      navOpen,
      setNavOpen,
      sidebarCollapsed,
      setSidebarCollapsed,
    }),
    [
      api, isMock, snapshot, loading, loadError, refreshDashboard, settings, saveSettings, theme,
      changeTheme, route, navigate, selectTask, activeConversationId, messages, streamingMessages, messagesFor,
      messagesLoading, messagesError, refreshMessages, appendMessage, recordSentMessage, taskDetail,
      taskLoading, taskError, selectedTaskId, refreshTaskDetail, inspectorOpen, markNotificationRead,
      toast, toasts, dismissToast, navOpen, sidebarCollapsed,
    ],
  );

  return <AppStoreContext.Provider value={value}>{children}</AppStoreContext.Provider>;
}

export function useAppStore(): AppStoreValue {
  const value = useContext(AppStoreContext);
  if (!value) throw new Error("useAppStore must be used inside AppStoreProvider");
  return value;
}

function applyDocumentTheme(theme: Theme): void {
  if (typeof document === "undefined") return;
  document.documentElement.dataset.theme = theme;
  document.documentElement.style.colorScheme = theme;
  const meta = document.querySelector('meta[name="theme-color"]');
  if (meta) meta.setAttribute("content", theme === "dark" ? "#111111" : "#f4f4f4");
}

function extractNotification(event: YouyouEvent): Notification | null {
  const payload = event.payload;
  const candidate = payload?.notification;
  if (!candidate || typeof candidate !== "object") return null;
  const value = candidate as Partial<Notification>;
  if (typeof value.title !== "string" || typeof value.body !== "string") return null;
  return value as Notification;
}

function extractMessage(event: YouyouEvent): Message | null {
  const candidate = event.payload?.message;
  if (!candidate || typeof candidate !== "object") return null;
  const value = candidate as Partial<Message>;
  if (typeof value.id !== "string" || typeof value.conversation_id !== "string") return null;
  return value as Message;
}

// Keep the imported Memory type available for typed consumers without changing
// the public store shape.
export type { Memory };
