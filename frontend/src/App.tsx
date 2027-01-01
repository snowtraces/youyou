import { useEffect, useRef } from "react";
import type { CSSProperties } from "react";
import { AlertTriangle, RefreshCw, X } from "lucide-react";
import { AppStoreProvider, useAppStore } from "./store/AppStore";
import { useInspectorWidth } from "./hooks/useInspectorWidth";
import { useMediaQuery } from "./hooks/useMediaQuery";
import { BrandMark, Sidebar, Topbar } from "./components/Shell";
import { ToastViewport } from "./components/ToastViewport";
import { TaskDetailView } from "./components/TaskDetailView";
import { Button, Spinner } from "./components/ui";
import { DashboardPage } from "./pages/DashboardPage";
import { ChatPage } from "./pages/ChatPage";
import { TasksPage } from "./pages/TasksPage";
import { SchedulesPage } from "./pages/SchedulesPage";
import { MemoriesPage } from "./pages/MemoriesPage";
import { ToolsPage } from "./pages/ToolsPage";
import { SettingsPage } from "./pages/SettingsPage";
import { cx } from "./lib/format";

function PageSwitch() {
  const { route } = useAppStore();
  return (
    <>
      {route.page === "dashboard" && <DashboardPage />}
      {route.page === "chat" && <ChatPage />}
      {route.page === "tasks" && <TasksPage />}
      {route.page === "schedules" && <SchedulesPage />}
      {route.page === "memories" && <MemoriesPage />}
      {route.page === "tools" && <ToolsPage />}
      {route.page === "settings" && <SettingsPage />}
    </>
  );
}

function BootGate({
  loading,
  error,
  onRetry,
}: {
  loading: boolean;
  error: string | null;
  onRetry: () => void;
}) {
  return (
    <div className="boot-screen">
      <div className="boot-card">
        <div className="boot-brand">
          <BrandMark size={36} />
          <h1>呦呦 <span>YOUYOU</span></h1>
        </div>
        {error && !loading ? (
          <>
            <div className="boot-error" role="alert">
              <AlertTriangle size={21} aria-hidden="true" />
              <div>
                <strong>无法连接本地服务</strong>
                <p>{error}</p>
              </div>
            </div>
            <div className="boot-actions">
              <Button variant="primary" icon={<RefreshCw size={15} />} onClick={onRetry}>重新加载</Button>
              <p>请确认本地服务正在运行。浏览器演示使用 <code>?mock=1</code>。</p>
            </div>
          </>
        ) : (
          <>
            <div className="boot-progress" role="status" aria-live="polite">
              <Spinner size={18} />
              <span>正在加载…</span>
            </div>
            <div className="boot-skeleton" aria-hidden="true">
              <span /><span /><span /><span />
            </div>
          </>
        )}
      </div>
    </div>
  );
}

function AppFrame() {
  const {
    snapshot,
    loading,
    loadError,
    refreshDashboard,
    route,
    navigate,
    selectedTaskId,
    inspectorOpen,
    setInspectorOpen,
    sidebarCollapsed,
    setSidebarCollapsed,
    navOpen,
    setNavOpen,
    isMock,
  } = useAppStore();
  const compactSidebar = useMediaQuery("(max-width: 1020px)");
  const overlayInspector = useMediaQuery("(max-width: 1399px)");
  const {
    inspectorWidth,
    minInspectorWidth,
    maxInspectorWidth,
    isResizing,
    onResizeStart,
    onResizeDoubleClick,
    onResizeKeyDown,
  } = useInspectorWidth();
  const previousPage = useRef(route.page);

  useEffect(() => {
    if (!window.location.hash) {
      window.history.replaceState(null, "", `${window.location.pathname}${window.location.search}#/dashboard`);
    }
    document.documentElement.dataset.mock = isMock ? "true" : "false";
  }, [isMock]);

  useEffect(() => {
    if (previousPage.current !== route.page) {
      previousPage.current = route.page;
      if (window.innerWidth < 1400) setInspectorOpen(false);
    }
  }, [route.page, setInspectorOpen]);

  useEffect(() => {
    if (overlayInspector) setInspectorOpen(false);
  }, [overlayInspector, setInspectorOpen]);

  const onMenu = () => {
    if (compactSidebar) setNavOpen(!navOpen);
    else setSidebarCollapsed((value) => !value);
  };

  if (!snapshot) {
    return <BootGate loading={loading} error={loadError} onRetry={() => void refreshDashboard(false)} />;
  }

  const showRail = route.page === "dashboard" || route.page === "chat";
  const openFullTask = () => {
    if (!selectedTaskId) return;
    navigate("tasks", { taskId: selectedTaskId });
    setInspectorOpen(false);
  };

  return (
    <div className={cx("app-shell", !compactSidebar && sidebarCollapsed && "sidebar-collapsed")}>
      <a className="skip-link" href="#main-content">跳到主要内容</a>
      <Sidebar />
      {navOpen && (
        <div
          className="sidebar-scrim"
          role="presentation"
          onClick={() => setNavOpen(false)}
        />
      )}

      <div className="app-main">
        <Topbar onMenu={onMenu} />
        <div
          className={cx("workspace", showRail && "workspace--rail")}
          style={{ "--inspector-width": `${inspectorWidth}px` } as CSSProperties}
        >
          <main
            id="main-content"
            className={cx("page-scroll", route.page === "chat" && "page-scroll--chat")}
            tabIndex={-1}
          >
            {loadError && (
              <div className="stale-banner" role="alert">
                <AlertTriangle size={15} aria-hidden="true" />
                <span>最近一次刷新没有成功：{loadError} 当前显示的是上一次读取到的内容。</span>
                <button type="button" onClick={() => void refreshDashboard(true)}>重试</button>
              </div>
            )}
            <PageSwitch />
          </main>

          {showRail && (
            <>
              <aside
                className={cx("inspector-rail", inspectorOpen && "is-open", isResizing && "is-resizing")}
                aria-label="任务巡检"
                aria-hidden={undefined}
              >
                <div
                  className={cx("inspector-resizer", isResizing && "is-resizing")}
                  role="separator"
                  aria-orientation="vertical"
                  aria-label="调整任务巡检宽度"
                  aria-valuemin={minInspectorWidth}
                  aria-valuemax={maxInspectorWidth}
                  aria-valuenow={inspectorWidth}
                  title="拖动调整宽度，双击恢复默认"
                  tabIndex={0}
                  onPointerDown={onResizeStart}
                  onDoubleClick={onResizeDoubleClick}
                  onKeyDown={onResizeKeyDown}
                />
                <header className="inspector-head">
                  <h2>任务巡检</h2>
                  <button
                    type="button"
                    className="icon-btn inspector-close"
                    aria-label="关闭任务巡检"
                    title="关闭"
                    onClick={() => setInspectorOpen(false)}
                  >
                    <X size={18} aria-hidden="true" />
                  </button>
                </header>
                <div className="inspector-scroll">
                  <TaskDetailView variant="inspector" onOpenFull={selectedTaskId ? openFullTask : undefined} />
                </div>
              </aside>
              {inspectorOpen && (
                <div
                  className="inspector-scrim"
                  role="presentation"
                  onClick={() => setInspectorOpen(false)}
                />
              )}
            </>
          )}
        </div>
      </div>
      <ToastViewport />
    </div>
  );
}

export default function App() {
  return (
    <AppStoreProvider>
      <AppFrame />
    </AppStoreProvider>
  );
}
