import { Fragment,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
} from "react";
import {
  AlertTriangle,
  ArrowUpRight,
  Check,
  ChevronDown,
  FolderOpen,
  ListChecks,
  Mic,
  MoreHorizontal,
  Pencil,
  Pin,
  PinOff,
  Plus,
  RefreshCw,
  Send,
  Settings,
  Square,
  Trash2,
  X,
} from "lucide-react";
import { ACTIVE_TASK_STATUSES, type Message, type Task } from "../api/types";
import { ChatTaskActivity } from "../components/ChatTaskActivity";
import { ChatTaskArtifactsPreview } from "../components/ChatMediaPreview";
import { MarkdownRenderer } from "../components/MarkdownView";
import { Button, ConfirmDialog, EmptyState, InlineNotice, Modal, SkeletonRows } from "../components/ui";
import { useVoiceInput, type VoiceReadiness } from "../hooks/useVoiceInput";
import { useAppStore } from "../store/AppStore";
import { cx, errorMessage, formatTime, taskStatusMeta } from "../lib/format";
import { normalizeWorkspacePath, workspaceDisplayName } from "../lib/workspace";

const SAMPLE_PROMPTS = [
  "把这周的产品例会记录整理成行动清单，标出负责人和截止时间。",
  "检查当前工作区在发布前还缺什么，先做只读检查，不要修改文件。",
  "帮我建立一个每天 09:00 的知识库简报任务，汇总新增记忆和未完成事项。",
];

interface PendingUser {
  content: string;
  conversationId: string | null;
}

export function ChatPage() {
  const {
    api,
    snapshot,
    activeConversationId,
    messages,
    streamingMessages,
    messagesFor,
    messagesLoading,
    messagesError,
    taskDetail,
    refreshMessages,
    refreshDashboard,
    recordSentMessage,
    selectTask,
    navigate,
    toast,
  } = useAppStore();
  const [draft, setDraft] = useState("");
  const [pendingUser, setPendingUser] = useState<PendingUser | null>(null);
  const [sending, setSending] = useState(false);
  const [sendError, setSendError] = useState<string | null>(null);
  const [convertingId, setConvertingId] = useState<string | null>(null);
  const [headerBusy, setHeaderBusy] = useState<"create" | "pin" | null>(null);
  const [renameOpen, setRenameOpen] = useState(false);
  const [renameValue, setRenameValue] = useState("");
  const [renameError, setRenameError] = useState<string | null>(null);
  const [renameBusy, setRenameBusy] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [workspaceBusy, setWorkspaceBusy] = useState<"pick" | "select" | "reset" | null>(null);
  const [workspacePanelOpen, setWorkspacePanelOpen] = useState(false);
  const [conversationMenuOpen, setConversationMenuOpen] = useState(false);
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  const conversationMenuRef = useRef<HTMLDetailsElement>(null);
  const activeConversationRef = useRef<string | null>(activeConversationId);

  useEffect(() => {
    if (!conversationMenuOpen) return;
    const closeOnOutsideClick = (event: PointerEvent) => {
      if (!conversationMenuRef.current?.contains(event.target as Node)) setConversationMenuOpen(false);
    };
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      setConversationMenuOpen(false);
      conversationMenuRef.current?.querySelector("summary")?.focus();
    };
    document.addEventListener("pointerdown", closeOnOutsideClick);
    document.addEventListener("keydown", closeOnEscape);
    return () => {
      document.removeEventListener("pointerdown", closeOnOutsideClick);
      document.removeEventListener("keydown", closeOnEscape);
    };
  }, [conversationMenuOpen]);
  activeConversationRef.current = activeConversationId;

  const conversations = snapshot?.conversations ?? [];
  const conversation = conversations.find((item) => item.id === activeConversationId) ?? null;
  const workspaceRoot = snapshot?.settings?.workspace_root ?? "";
  const workspacePath = conversation?.workspace ?? "";
  const workspaceIsDefault = conversation ? conversation.workspace_is_default : true;
  const workspaceName = workspaceIsDefault ? "默认工作区" : workspaceDisplayName(workspacePath);
  const workspaceDirectories = snapshot?.settings?.allowed_directories ?? [];
  const workspaceChoices = [
    ...workspaceDirectories
      .filter((path, index, paths) =>
        paths.findIndex((candidate) => normalizeWorkspacePath(candidate) === normalizeWorkspacePath(path)) === index,
      )
      .map((path) => ({ path, name: workspaceDisplayName(path) })),
  ];
  if (!workspaceIsDefault && workspacePath && !workspaceChoices.some(
    (choice) => normalizeWorkspacePath(choice.path) === normalizeWorkspacePath(workspacePath),
  )) {
    workspaceChoices.unshift({ path: workspacePath, name: workspaceDisplayName(workspacePath) });
  }
  const tasks = snapshot?.tasks ?? [];
  const taskMap = useMemo(() => new Map<string, Task>(tasks.map((task) => [task.id, task])), [tasks]);
  const loadedMessages = messagesFor === activeConversationId ? messages : [];
  const activeStreams = useMemo(
    () =>
      Object.values(streamingMessages)
        .filter((item) => item.conversationId === activeConversationId && item.content.length > 0)
        .sort((a, b) => a.updatedAt - b.updatedAt),
    [streamingMessages, activeConversationId],
  );
  const streamSignature = activeStreams.map((item) => `${item.taskId}:${item.content.length}`).join("|");
  const activeTaskSignature = useMemo(() => {
    const active = tasks.filter(
      (task) => task.conversation_id === activeConversationId && ACTIVE_TASK_STATUSES.has(task.status),
    );
    if (active.length === 0) return "";
    return active
      .map((task) => {
        if (taskDetail?.task.id === task.id) {
          const stepSig = (taskDetail.steps ?? []).map((s) => `${s.id}:${s.status}`).join(",");
          const approvalCount = (taskDetail.approvals ?? []).filter((a) => a.status === "pending").length;
          return `${task.id}:${task.status}:${stepSig}:${approvalCount}:${(taskDetail.events ?? []).length}`;
        }
        return `${task.id}:${task.status}`;
      })
      .join("|");
  }, [tasks, activeConversationId, taskDetail]);
  const waitingForMessages = Boolean(activeConversationId) && (messagesLoading || messagesFor !== activeConversationId);

  const checkVoiceReady = useCallback(async (): Promise<VoiceReadiness> => {
    try {
      const status = await api.VoiceStatus();
      const mode = String(status.mode);
      if (mode === "disabled") {
        return {
          ok: false,
          needsSetup: true,
          message: "语音输入已关闭，请前往设置 → 语音启用。",
        };
      }
      if (mode === "sensevoice" && (!status.model_ready || !status.runtime_ready)) {
        return {
          ok: false,
          needsSetup: true,
          message: "SenseVoice 资源未就绪，请前往设置 → 语音准备。",
        };
      }
      return { ok: true };
    } catch {
      // Let the real transcription call surface the backend's Chinese error.
      return { ok: true };
    }
  }, [api]);

  const handleVoiceText = useCallback(
    (text: string) => {
      setDraft((prev) => {
        const base = prev.replace(/\s+$/, "");
        return base ? `${base} ${text}` : text;
      });
      setSendError(null);
      toast("info", "已填入输入框，请确认后发送。");
      window.requestAnimationFrame(() => textareaRef.current?.focus());
    },
    [toast],
  );

  const transcribeVoice = useCallback((base64: string) => api.TranscribeAudio(base64), [api]);
  const voice = useVoiceInput({
    transcribe: transcribeVoice,
    checkReady: checkVoiceReady,
    onText: handleVoiceText,
    onError: (message) => toast("error", message),
  });
  const voiceBarActive = voice.state.phase !== "idle";
  const voiceBusy = voice.state.phase === "starting" || voice.state.phase === "recording" || voice.state.phase === "recognizing";

  // Auto-grow the multiline input.
  useEffect(() => {
    const area = textareaRef.current;
    if (!area) return;
    area.style.height = "auto";
    area.style.height = `${Math.min(area.scrollHeight, 168)}px`;
  }, [draft]);

  // Keep the newest message / optimistic bubble in view.
  useEffect(() => {
    const scroller = scrollRef.current;
    if (!scroller) return;
    const reduce = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    const timer = window.setTimeout(() => {
      scroller.scrollTo({ top: scroller.scrollHeight, behavior: reduce ? "auto" : "smooth" });
    }, 60);
    return () => window.clearTimeout(timer);
  }, [loadedMessages.length, activeConversationId, pendingUser, waitingForMessages, streamSignature, activeTaskSignature]);

  const handleSend = async () => {
    const content = draft.trim();
    if (!content || sending || voiceBusy || workspaceBusy !== null) return;
    setSending(true);
    setSendError(null);
    const targetConversation = activeConversationId;
    setPendingUser({ content, conversationId: targetConversation });
    setDraft("");
    try {
      const result = await api.SendMessage({ conversation_id: targetConversation ?? "", content });
      if (!result) throw new Error("消息发送失败，服务没有返回消息记录。");
      const resolvedConversation = result.user_message.conversation_id;
      if (!targetConversation) {
        await refreshDashboard(true);
        navigate("chat", { conversationId: resolvedConversation, taskId: result.task?.id });
      } else {
        recordSentMessage(result);
        await refreshDashboard(true);
      }
      setPendingUser(null);
    } catch (caught) {
      const message = errorMessage(caught);
      setSendError(message);
      toast("error", message);
      setPendingUser(null);
      if (activeConversationRef.current === targetConversation) {
        setDraft((previous) => (previous.trim() ? previous : content));
      }
      window.requestAnimationFrame(() => textareaRef.current?.focus());
    } finally {
      setSending(false);
    }
  };

  const handleComposerKeyDown = (event: ReactKeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key === "Escape") {
      if (renameOpen || deleteOpen || workspacePanelOpen || conversationMenuOpen) return;
      event.currentTarget.blur();
      return;
    }
    if (event.key !== "Enter") return;
    // Enter confirms an IME candidate while composing; it must never submit.
    if (event.nativeEvent.isComposing || event.keyCode === 229) return;
    if (event.shiftKey || event.altKey) return;
    event.preventDefault();
    void handleSend();
  };

  // Standard chat reading & navigation shortcuts when not typing in an input or modal.
  useEffect(() => {
    const isEditableTarget = (target: EventTarget | null) => {
      if (!(target instanceof HTMLElement)) return false;
      if (target.isContentEditable) return true;
      const tag = target.tagName;
      return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
    };

    const isInteractiveTarget = (target: EventTarget | null) => {
      if (!(target instanceof HTMLElement)) return false;
      return Boolean(target.closest("button, a, summary, [role='button'], [role='link'], [role='switch'], [role='tab']"));
    };

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || event.keyCode === 229) return;
      if (renameOpen || deleteOpen || workspacePanelOpen || conversationMenuOpen) return;
      if (document.querySelector(".modal-backdrop")) return;
      if (isEditableTarget(event.target)) return;

      const scroller = scrollRef.current;
      if (!scroller) return;

      const key = event.key;
      const hasMetaOrCtrl = event.ctrlKey || event.metaKey;
      const pageStep = Math.max(160, Math.round(scroller.clientHeight * 0.85));
      const reduce = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
      const behavior: ScrollBehavior = reduce ? "auto" : "smooth";

      if (key === "/" && !hasMetaOrCtrl && !event.altKey && !event.shiftKey) {
        event.preventDefault();
        textareaRef.current?.focus();
        return;
      }

      if (hasMetaOrCtrl || event.altKey) return;

      if (key === " " || event.code === "Space") {
        if (isInteractiveTarget(event.target)) return;
        event.preventDefault();
        scroller.scrollBy({ top: event.shiftKey ? -pageStep : pageStep, behavior });
        return;
      }

      if (key === "PageDown") {
        event.preventDefault();
        scroller.scrollBy({ top: pageStep, behavior });
      } else if (key === "PageUp") {
        event.preventDefault();
        scroller.scrollBy({ top: -pageStep, behavior });
      } else if (key === "ArrowDown" && !isInteractiveTarget(event.target)) {
        event.preventDefault();
        scroller.scrollBy({ top: 96, behavior: "auto" });
      } else if (key === "ArrowUp" && !isInteractiveTarget(event.target)) {
        event.preventDefault();
        scroller.scrollBy({ top: -96, behavior: "auto" });
      } else if (key === "Home") {
        event.preventDefault();
        scroller.scrollTo({ top: 0, behavior });
      } else if (key === "End") {
        event.preventDefault();
        scroller.scrollTo({ top: scroller.scrollHeight, behavior });
      }
    };

    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [renameOpen, deleteOpen, workspacePanelOpen, conversationMenuOpen]);

  const focusTextarea = () => window.requestAnimationFrame(() => textareaRef.current?.focus());
  const applyPrompt = (prompt: string) => {
    setDraft(prompt);
    setSendError(null);
    focusTextarea();
  };

  const createConversation = async () => {
    if (headerBusy) return;
    setHeaderBusy("create");
    try {
      const created = await api.CreateConversation("");
      if (!created) throw new Error("新建对话失败，请稍后重试。");
      await refreshDashboard(true);
      navigate("chat", { conversationId: created.id });
      setDraft("");
      setSendError(null);
      setPendingUser(null);
      toast("success", "已创建新对话");
      focusTextarea();
    } catch (error) {
      toast("error", errorMessage(error));
    } finally {
      setHeaderBusy(null);
    }
  };

  const ensureWorkspaceConversation = async () => {
    if (conversation) return conversation;
    const created = await api.CreateConversation("");
    if (!created) throw new Error("新建对话失败，请稍后重试。");
    await refreshDashboard(true);
    navigate("chat", { conversationId: created.id });
    return created;
  };

  const addWorkspace = async () => {
    if (workspaceBusy || headerBusy || sending) return;
    setWorkspaceBusy("pick");
    try {
      let target = conversation;
      let picked: string;
      if (target) {
        picked = await api.PickWorkspaceFolder(target.workspace);
        if (!picked) return;
      } else {
        // Pick before creating an empty conversation so cancelling the native
        // dialog leaves no side effects.
        picked = await api.PickWorkspaceFolder(workspaceRoot);
        if (!picked) return;
        target = await ensureWorkspaceConversation();
      }
      const updated = await api.SetConversationWorkspace(target.id, picked);
      if (!updated) throw new Error("更新工作区失败，请稍后重试。");
      await refreshDashboard(true);
      setWorkspacePanelOpen(false);
      toast("success", "已切换工作区；新发送的消息将在此工作区执行。");
    } catch (error) {
      toast("error", errorMessage(error));
    } finally {
      setWorkspaceBusy(null);
    }
  };

  const selectWorkspace = async (selectedPath: string) => {
    if (workspaceBusy || headerBusy || sending) return;
    if (conversation && normalizeWorkspacePath(conversation.workspace) === normalizeWorkspacePath(selectedPath)) {
      setWorkspacePanelOpen(false);
      return;
    }
    setWorkspaceBusy("select");
    try {
      const target = conversation ?? await ensureWorkspaceConversation();
      const updated = await api.SetConversationWorkspace(target.id, selectedPath);
      if (!updated) throw new Error("更新工作区失败，请稍后重试。");
      await refreshDashboard(true);
      setWorkspacePanelOpen(false);
      toast("success", "已切换工作区；新发送的消息将在此工作区执行。");
    } catch (error) {
      toast("error", errorMessage(error));
    } finally {
      setWorkspaceBusy(null);
    }
  };

  const resetWorkspace = async () => {
    if (workspaceBusy || headerBusy || sending) return;
    if (workspaceIsDefault) {
      setWorkspacePanelOpen(false);
      return;
    }
    if (!conversation) return;
    setWorkspaceBusy("reset");
    try {
      const updated = await api.ResetConversationWorkspace(conversation.id);
      if (!updated) throw new Error("恢复默认工作区失败，请稍后重试。");
      await refreshDashboard(true);
      setWorkspacePanelOpen(false);
      toast("success", "已恢复默认工作区。");
    } catch (error) {
      toast("error", errorMessage(error));
    } finally {
      setWorkspaceBusy(null);
    }
  };

  const togglePin = async () => {
    if (!conversation || headerBusy) return;
    setHeaderBusy("pin");
    try {
      const updated = await api.UpdateConversation(conversation.id, conversation.title, !conversation.pinned);
      if (!updated) throw new Error("更新置顶状态失败，请稍后重试。");
      await refreshDashboard(true);
      toast("info", updated.pinned ? "已置顶对话" : "已取消置顶");
    } catch (error) {
      toast("error", errorMessage(error));
    } finally {
      setHeaderBusy(null);
    }
  };

  const openRename = () => {
    if (!conversation) return;
    setRenameValue(conversation.title);
    setRenameError(null);
    setRenameOpen(true);
  };

  const submitRename = async () => {
    if (!conversation || renameBusy) return;
    const title = renameValue.trim();
    if (!title) {
      setRenameError("对话标题不能为空。");
      return;
    }
    if (Array.from(title).length > 80) {
      setRenameError("对话标题不能超过 80 个字符。");
      return;
    }
    setRenameBusy(true);
    setRenameError(null);
    try {
      const updated = await api.UpdateConversation(conversation.id, title, conversation.pinned);
      if (!updated) throw new Error("重命名失败，请稍后重试。");
      await refreshDashboard(true);
      setRenameOpen(false);
      toast("success", "对话已重命名");
    } catch (error) {
      const message = errorMessage(error);
      setRenameError(message);
      toast("error", message);
    } finally {
      setRenameBusy(false);
    }
  };

  const deleteConversation = async () => {
    if (!conversation || deleteBusy) return;
    setDeleteBusy(true);
    try {
      const remaining = conversations
        .filter((item) => item.id !== conversation.id)
        .sort((a, b) => b.updated_at - a.updated_at);
      await api.DeleteConversation(conversation.id);
      await refreshDashboard(true);
      setDeleteOpen(false);
      setPendingUser(null);
      setDraft("");
      setSendError(null);
      navigate("chat", remaining[0] ? { conversationId: remaining[0].id } : {});
      toast("success", "对话已删除");
    } catch (error) {
      toast("error", errorMessage(error));
    } finally {
      setDeleteBusy(false);
    }
  };

  const convertMessage = async (message: Message) => {
    if (convertingId) return;
    setConvertingId(message.id);
    try {
      const task = await api.CreateTaskFromMessage(message.id);
      if (!task) throw new Error("创建任务失败，请稍后重试。");
      toast("success", `已从消息创建任务「${task.title}」`);
      const active = activeConversationRef.current;
      await Promise.all([
        refreshDashboard(true),
        active ? refreshMessages(active, true) : Promise.resolve(),
      ]);
      selectTask(task.id);
    } catch (error) {
      toast("error", errorMessage(error));
    } finally {
      setConvertingId(null);
    }
  };

  const voiceButtonLabel =
    voice.state.phase === "recording" ? "停止录音并识别" : voice.state.phase === "error" ? "重试语音输入" : "开始本地语音输入";

  return (
    <div className="chat-page">
      <section className="chat-panel" aria-label="对话面板">
        <header className="chat-head">
          <div className="chat-head__title">
            <h2 title={conversation?.title}>{conversation?.title ?? "新对话"}</h2>
            {conversation && (
              <p>{conversation.message_count} 条消息 · 更新于 {formatTime(conversation.updated_at)}</p>
            )}
          </div>
          <div className="chat-head__actions">
            <button
              type="button"
              className="btn btn--primary btn--sm chat-new"
              onClick={() => void createConversation()}
              disabled={headerBusy !== null}
              aria-label="新建对话"
            >
              {headerBusy === "create" ? <RefreshCw size={14} className="spin" aria-hidden="true" /> : <Plus size={15} aria-hidden="true" />}
              <span>新对话</span>
            </button>
            {conversation && (
              <details
                className="chat-actions-menu"
                ref={conversationMenuRef}
                open={conversationMenuOpen}
                onToggle={(event) => setConversationMenuOpen(event.currentTarget.open)}
              >
                <summary className="icon-btn" aria-label="更多会话操作" title="更多会话操作">
                  <MoreHorizontal size={18} aria-hidden="true" />
                </summary>
                <div className="chat-actions-menu__panel" aria-label="会话操作">
                  <button
                    type="button"
                    disabled={headerBusy !== null}
                    aria-pressed={conversation.pinned}
                    onClick={() => {
                      setConversationMenuOpen(false);
                      void togglePin();
                    }}
                  >
                    {conversation.pinned ? <PinOff size={15} aria-hidden="true" /> : <Pin size={15} aria-hidden="true" />}
                    {conversation.pinned ? "取消置顶" : "置顶对话"}
                  </button>
                  <button
                    type="button"
                    disabled={headerBusy !== null}
                    onClick={() => {
                      setConversationMenuOpen(false);
                      openRename();
                    }}
                  >
                    <Pencil size={15} aria-hidden="true" />
                    重命名
                  </button>
                  <button
                    type="button"
                    className="is-danger"
                    disabled={headerBusy !== null}
                    onClick={() => {
                      setConversationMenuOpen(false);
                      setDeleteOpen(true);
                    }}
                  >
                    <Trash2 size={15} aria-hidden="true" />
                    删除对话
                  </button>
                </div>
              </details>
            )}
          </div>
        </header>

        <div className="chat-scroll" ref={scrollRef} tabIndex={-1} aria-label="对话消息区域">
          {waitingForMessages ? (
            <div className="chat-loading">
              <SkeletonRows count={3} />
              <span className="sr-only" role="status">正在加载对话消息…</span>
            </div>
          ) : messagesError ? (
            <EmptyState
              icon={AlertTriangle}
              title="消息加载失败"
              description={messagesError}
              action={
                activeConversationId && (
                  <Button
                    size="sm"
                    icon={<RefreshCw size={14} />}
                    onClick={() => void refreshMessages(activeConversationId, false)}
                  >
                    重新加载
                  </Button>
                )
              }
            />
          ) : loadedMessages.length === 0 && activeStreams.length === 0 && !pendingUser ? (
            <div className="chat-empty">
              <p className="chat-empty__title">输入消息，或从示例开始</p>
              <div className="prompt-list" aria-label="示例任务">
                {SAMPLE_PROMPTS.map((sample) => (
                  <button key={sample} type="button" className="prompt-item" onClick={() => applyPrompt(sample)}>
                    {sample}
                  </button>
                ))}
              </div>
            </div>
          ) : (
            <div className="message-list" role="log" aria-label="对话消息" aria-live="polite">
              {loadedMessages.map((message) => {
                const linkedTask = message.task_id ? taskMap.get(message.task_id) : undefined;
                const showActivity = Boolean(
                  message.role === "user" && linkedTask && ACTIVE_TASK_STATUSES.has(linkedTask.status),
                );
                return (
                  <Fragment key={message.id}>
                    <MessageItem
                      message={message}
                      task={linkedTask}
                      detailGeneratedFiles={taskDetail?.task.id === message.task_id ? (taskDetail?.generated_files ?? undefined) : undefined}
                      converting={convertingId === message.id}
                      convertingAnother={convertingId !== null && convertingId !== message.id}
                      onConvert={() => void convertMessage(message)}
                      onSelectTask={(taskId) => selectTask(taskId)}
                    />
                    {showActivity && linkedTask && (
                      <ChatTaskActivity task={linkedTask} detail={taskDetail} />
                    )}
                  </Fragment>
                );
              })}
              {activeStreams.map((stream) => (
                <article
                  key={`stream-${stream.taskId}`}
                  className="message message--assistant message--streaming"
                  aria-label="正在生成的回复"
                >
                  <div className="message__main">
                    <div className="message__bubble assistant-bubble">
                      <MarkdownRenderer content={stream.content} />
                      <span className="stream-cursor" aria-hidden="true" />
                    </div>
                    <div className="message__meta">
                      <span>正在生成…</span>
                      <button
                        type="button"
                        className="message-task-chip"
                        onClick={() => selectTask(stream.taskId)}
                        title="在右侧任务巡检中查看"
                        aria-label="查看关联任务"
                      >
                        <ListChecks size={13} aria-hidden="true" />
                        查看任务
                        <ArrowUpRight size={12} aria-hidden="true" />
                      </button>
                    </div>
                  </div>
                </article>
              ))}
              {pendingUser &&
                (pendingUser.conversationId === activeConversationId ||
                  (pendingUser.conversationId === null && activeConversationId === null)) && (
                  <div className="message message--user message--pending" aria-label="正在发送的消息">
                    <div className="message__main">
                      <div className="message__bubble user-bubble">{pendingUser.content}</div>
                      <div className="message__meta">
                        <span>发送中…</span>
                      </div>
                    </div>
                  </div>
                )}
            </div>
          )}
        </div>

        <footer className="composer-wrap">
          {voiceBarActive && (
            <div
              className={cx("voice-bar", voice.state.phase === "error" && "voice-bar--error")}
              role={voice.state.phase === "error" ? "alert" : "status"}
              aria-live="polite"
            >
              {voice.state.phase === "error" ? (
                <>
                  <AlertTriangle size={16} aria-hidden="true" />
                  <span className="voice-bar__text">{voice.state.errorMessage ?? "语音输入失败"}</span>
                  {voice.state.needsSetup && (
                    <Button
                      size="sm"
                      variant="secondary"
                      icon={<Settings size={14} />}
                      onClick={() => navigate("settings", { settingsTab: "voice" })}
                    >
                      前往语音设置
                    </Button>
                  )}
                  <button type="button" className="icon-btn icon-btn--small" aria-label="关闭语音错误提示" onClick={voice.clearError}>
                    <X size={15} aria-hidden="true" />
                  </button>
                </>
              ) : voice.state.phase === "recording" ? (
                <>
                  <span className="recording-dot" aria-hidden="true" />
                  <span className="voice-bar__text">正在聆听 <strong>{formatElapsed(voice.state.elapsedMs)}</strong></span>
                  <span className="voice-wave" aria-hidden="true">
                    {Array.from({ length: 9 }).map((_, index) => <i key={index} />)}
                  </span>
                  <Button size="sm" variant="primary" icon={<Square size={12} fill="currentColor" />} onClick={voice.stop}>
                    停止并识别
                  </Button>
                  <Button size="sm" variant="ghost" icon={<X size={14} />} onClick={voice.cancel}>
                    取消
                  </Button>
                </>
              ) : (
                <>
                  <RefreshCw size={15} className="spin" aria-hidden="true" />
                  <span className="voice-bar__text">
                    {voice.state.phase === "starting" ? "正在准备麦克风…" : "正在识别为文字…"}
                  </span>
                  <Button size="sm" variant="ghost" icon={<X size={14} />} onClick={voice.cancel}>
                    取消
                  </Button>
                </>
              )}
            </div>
          )}

          {sendError && (
            <InlineNotice
              tone="danger"
              title="消息未发送"
              action={
                <button
                  type="button"
                  className="icon-btn icon-btn--small"
                  aria-label="关闭发送错误"
                  onClick={() => setSendError(null)}
                >
                  <X size={15} aria-hidden="true" />
                </button>
              }
            >
              {sendError} 内容已保留在输入框。
            </InlineNotice>
          )}

          <div className={cx("composer", sending && "is-sending")}>
            <textarea
              ref={textareaRef}
              className="composer__input"
              value={draft}
              onChange={(event) => {
                setDraft(event.target.value);
                if (sendError) setSendError(null);
              }}
              onKeyDown={handleComposerKeyDown}
              placeholder={sending ? "正在发送…" : workspaceBusy !== null ? "正在更新工作区…" : "输入消息…"}
              aria-label="消息内容"
              rows={1}
              disabled={sending || workspaceBusy !== null}
            />
            <div className="composer__toolbar">
              <div className="composer__tools" aria-label="会话工作区">
                <button
                  type="button"
                  className={cx("composer__workspace-btn", !workspaceIsDefault && "is-bound")}
                  title="切换工作区"
                  aria-label={`当前工作区：${workspaceName}。点击切换工作区`}
                  aria-haspopup="dialog"
                  aria-expanded={workspacePanelOpen}
                  disabled={sending || headerBusy !== null || workspaceBusy !== null}
                  onClick={() => setWorkspacePanelOpen(true)}
                >
                  {workspaceBusy !== null ? (
                    <RefreshCw size={13} className="spin" aria-hidden="true" />
                  ) : (
                    <FolderOpen size={13} aria-hidden="true" />
                  )}
                  <span className="composer__workspace-name">{workspaceName}</span>
                  <ChevronDown size={12} aria-hidden="true" />
                </button>
              </div>
              <div className="composer__send-wrap">
                <button
                  type="button"
                  className={cx("composer__mic", voice.state.phase === "recording" && "is-recording")}
                  aria-label={voiceButtonLabel}
                  aria-pressed={voice.state.phase === "recording"}
                  title={
                    voice.state.phase === "recording"
                      ? "停止录音并识别"
                      : voice.state.phase === "starting" || voice.state.phase === "recognizing"
                        ? "语音处理中"
                        : "语音输入（不自动发送）"
                  }
                  disabled={
                    sending ||
                    (voice.state.phase !== "idle" &&
                      voice.state.phase !== "error" &&
                      voice.state.phase !== "recording")
                  }
                  onClick={() => {
                    if (voice.state.phase === "recording") voice.stop();
                    else void voice.start();
                  }}
                >
                  {voice.state.phase === "recording" ? (
                    <Square size={12} fill="currentColor" aria-hidden="true" />
                  ) : (
                    <Mic size={14} aria-hidden="true" />
                  )}
                  <span>{voice.state.phase === "recording" ? "录音中" : "语音"}</span>
                </button>
                <button
                  type="button"
                  className="btn btn--primary composer__send"
                  onClick={() => void handleSend()}
                  disabled={!draft.trim() || sending || voiceBusy || workspaceBusy !== null}
                  aria-label={sending ? "正在发送消息" : "发送消息"}
                >
                  {sending ? <RefreshCw size={14} className="spin" aria-hidden="true" /> : <Send size={14} aria-hidden="true" />}
                  <span>{sending ? "发送中" : "发送"}</span>
                </button>
              </div>
            </div>
          </div>
        </footer>
      </section>

      <Modal
        open={workspacePanelOpen}
        onClose={() => setWorkspacePanelOpen(false)}
        title="工作区"
        description="选择此对话使用的工作区。切换仅影响新发送的消息和新建任务。"
        size="sm"
        busy={workspaceBusy !== null}
      >
        <div className="workspace-picker">
          <span className="workspace-picker__label">可用工作区</span>
          <button
            type="button"
            className={cx("workspace-picker__option", workspaceIsDefault && "is-selected")}
            disabled={workspaceBusy !== null || sending || headerBusy !== null}
            onClick={() => void resetWorkspace()}
          >
            <span className="workspace-picker__icon"><FolderOpen size={16} aria-hidden="true" /></span>
            <span className="workspace-picker__text">
              <strong>默认工作区</strong>
              <small>由应用为此对话单独管理</small>
            </span>
            {workspaceIsDefault && <Check size={16} className="workspace-picker__check" aria-label="当前工作区" />}
          </button>
          {workspaceChoices.map((choice) => {
            const selected = !workspaceIsDefault &&
              normalizeWorkspacePath(choice.path) === normalizeWorkspacePath(workspacePath);
            return (
              <button
                type="button"
                className={cx("workspace-picker__option", selected && "is-selected")}
                key={choice.path}
                disabled={workspaceBusy !== null || sending || headerBusy !== null}
                onClick={() => void selectWorkspace(choice.path)}
              >
                <span className="workspace-picker__icon"><FolderOpen size={16} aria-hidden="true" /></span>
                <span className="workspace-picker__text">
                  <strong>{choice.name}</strong>
                  <small>{selected ? "当前工作区" : "已授权目录"}</small>
                </span>
                {selected && <Check size={16} className="workspace-picker__check" aria-label="当前工作区" />}
              </button>
            );
          })}
          <div className="workspace-picker__divider" />
          <Button
            variant="secondary"
            icon={workspaceBusy === "pick" ? <RefreshCw size={15} className="spin" /> : <Plus size={15} />}
            disabled={workspaceBusy !== null || sending || headerBusy !== null}
            onClick={() => void addWorkspace()}
          >
            添加工作区文件夹
          </Button>
        </div>
      </Modal>

      <Modal
        open={renameOpen}
        onClose={() => !renameBusy && setRenameOpen(false)}
        title="重命名对话"
        size="sm"
        busy={renameBusy}
        footer={
          <>
            <Button onClick={() => setRenameOpen(false)} disabled={renameBusy}>
              取消
            </Button>
            <Button variant="primary" onClick={() => void submitRename()} loading={renameBusy}>
              保存标题
            </Button>
          </>
        }
      >
        <div className="field">
          <label htmlFor="rename-conversation">对话标题</label>
          <input
            id="rename-conversation"
            data-autofocus
            value={renameValue}
            maxLength={80}
            onChange={(event) => {
              setRenameValue(event.target.value);
              if (renameError) setRenameError(null);
            }}
            onKeyDown={(event) => {
              if (event.key === "Enter") {
                event.preventDefault();
                void submitRename();
              }
            }}
            aria-invalid={Boolean(renameError) || undefined}
            aria-describedby={renameError ? "rename-error" : undefined}
          />
          {renameError && (
            <p className="field-error" id="rename-error" role="alert">
              {renameError}
            </p>
          )}
        </div>
      </Modal>

      <ConfirmDialog
        open={deleteOpen}
        onClose={() => !deleteBusy && setDeleteOpen(false)}
        onConfirm={() => void deleteConversation()}
        title="删除这个对话？"
        description={conversation ? `删除「${conversation.title}」及全部消息，无法恢复。已创建的任务会保留。` : ""}
        confirmLabel="删除对话"
        busy={deleteBusy}
      />
    </div>
  );
}

function MessageItem({
  message,
  task,
  detailGeneratedFiles,
  converting,
  convertingAnother,
  onConvert,
  onSelectTask,
}: {
  message: Message;
  task?: Task;
  detailGeneratedFiles?: string[];
  converting: boolean;
  convertingAnother: boolean;
  onConvert: () => void;
  onSelectTask: (taskId: string) => void;
}) {
  const isUser = message.role === "user";
  const meta = task ? taskStatusMeta(task.status) : null;
  const taskLabel = task ? `任务 · ${meta?.label ?? task.status}` : "查看关联任务";
  const showArtifactPreview = !isUser && Boolean(message.task_id) && (!task || !ACTIVE_TASK_STATUSES.has(task.status));

  return (
    <article className={cx("message", isUser ? "message--user" : "message--assistant")}>
      <div className="message__main">
        <div className={cx("message__bubble", isUser ? "user-bubble" : "assistant-bubble")}>
          {isUser ? message.content : <MarkdownRenderer content={message.content} taskId={message.task_id} />}
        </div>
        {showArtifactPreview && message.task_id && (
          <ChatTaskArtifactsPreview
            taskId={message.task_id}
            initialFiles={detailGeneratedFiles}
          />
        )}
        <div className="message__meta">
          <span>{formatTime(message.created_at)}</span>
          {isUser && <span>你</span>}
          {message.task_id ? (
            <button
              type="button"
              className={cx("message-task-chip", meta && `tone-${meta.tone}`)}
              onClick={() => onSelectTask(message.task_id!)}
              title="在右侧任务巡检中查看"
              aria-label={`${taskLabel}，点击查看任务`}
            >
              {meta?.spin ? (
                <meta.icon size={13} className="icon spin" aria-hidden="true" />
              ) : (
                <ListChecks size={13} aria-hidden="true" />
              )}
              {taskLabel}
              <ArrowUpRight size={12} aria-hidden="true" />
            </button>
          ) : (
            <button
              type="button"
              className="message-convert"
              onClick={onConvert}
              disabled={converting || convertingAnother}
              aria-label="将这条消息转为任务"
            >
              {converting ? <RefreshCw size={12} className="spin" aria-hidden="true" /> : <Plus size={13} aria-hidden="true" />}
              {converting ? "正在创建任务…" : "将消息转为任务"}
            </button>
          )}
        </div>
      </div>
    </article>
  );
}

function formatElapsed(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000));
  const minutes = Math.floor(total / 60).toString().padStart(2, "0");
  const seconds = (total % 60).toString().padStart(2, "0");
  return `${minutes}:${seconds}`;
}
