import { useEffect, useMemo, useRef, useState } from "react";
import {
  Archive,
  Brain,
  Lock,
  LockOpen,
  Pencil,
  Plus,
  RefreshCw,
  RotateCcw,
  Search,
  Star,
  Trash2,
  X,
} from "lucide-react";
import {
  MEMORY_TYPE_LABELS,
  MemoryType,
  type Memory,
  type MemoryForest,
  type MemoryInput,
  type MemoryNode,
  type MemoryTree,
  type MemoryTopic,
} from "../api/types";
import { Badge, Button, ConfirmDialog, EmptyState, InlineNotice, Modal, SkeletonRows } from "../components/ui";
import { cx, errorMessage, formatFullTime } from "../lib/format";
import { useAppStore } from "../store/AppStore";

const TOPICS: Record<string, Array<{ key: string; title: string }>> = {
  user: [
    { key: "user.communication", title: "沟通偏好" },
    { key: "user.workflow", title: "工作方式" },
    { key: "user.identity", title: "身份背景" },
    { key: "user.tech", title: "技术偏好" },
    { key: "user.other", title: "其他用户信息" },
  ],
  project: [
    { key: "project.overview", title: "项目概览" },
    { key: "project.stack", title: "技术栈与架构" },
    { key: "project.constraints", title: "约束与规范" },
    { key: "project.decisions", title: "决策记录" },
    { key: "project.workflow", title: "协作约定" },
    { key: "project.experience", title: "经验教训" },
    { key: "project.other", title: "其他项目信息" },
  ],
};

const SOURCE_LABELS: Record<string, string> = {
  auto_extract: "自动沉淀",
  auto_merge: "自动归并",
  user_explicit: "用户明确说明",
  conversation: "对话",
  task: "任务",
  manual: "手动录入",
  file: "文件",
  reflection: "反思总结",
};

const SOURCE_OPTIONS = [
  "user_explicit",
  "conversation",
  "task",
  "file",
  "reflection",
  "manual",
];

interface MemoryForm {
  title: string;
  content: string;
  memoryType: MemoryType;
  topicKey: string;
  scopeId: string;
  sourceType: string;
  sourceId: string;
  importance: number;
  status: "active" | "archived";
}

type MemoryField = "title" | "content" | "sourceType" | "form";

const EMPTY_FOREST: MemoryForest = { trees: [], other: [] };

function defaultTopicFor(type: MemoryType): string {
  switch (type) {
    case MemoryType.MemoryUser:
      return "user.other";
    case MemoryType.MemoryExperience:
      return "project.experience";
    case MemoryType.MemoryProject:
      return "project.other";
    default:
      return "";
  }
}

function emptyForm(): MemoryForm {
  return {
    title: "",
    content: "",
    memoryType: MemoryType.MemoryProject,
    topicKey: "project.other",
    scopeId: "",
    sourceType: "user_explicit",
    sourceId: "",
    importance: 3,
    status: "active",
  };
}

function formFromMemory(memory: Memory): MemoryForm {
  const type = memory.memory_type;
  return {
    title: memory.title,
    content: memory.content,
    memoryType: type,
    topicKey: memory.topic_key ?? defaultTopicFor(type),
    scopeId: memory.scope_id ?? "",
    sourceType: memory.source_type,
    sourceId: memory.source_id ?? "",
    importance: memory.importance,
    status: memory.status === "archived" ? "archived" : "active",
  };
}

function scopeKey(tree: MemoryTree): string {
  return `${tree.scope_type}:${tree.scope_id ?? ""}`;
}

function topicOptions(type: MemoryType): Array<{ key: string; title: string }> {
  if (type === MemoryType.MemoryUser) return TOPICS.user;
  if (type === MemoryType.MemoryProject || type === MemoryType.MemoryExperience) return TOPICS.project;
  return [];
}

function treeMatches(tree: MemoryTree, query: string): boolean {
  if (!query) return true;
  const needle = query.toLowerCase();
  const parts: string[] = [tree.title, tree.root.title, tree.root.summary, tree.root.topic_key ?? ""];
  for (const topic of tree.topics ?? []) {
    parts.push(topic.node.title, topic.node.summary, topic.node.topic_key ?? "");
    for (const fact of topic.facts ?? []) parts.push(fact.title, fact.content, fact.source_type, fact.subject_key ?? "");
  }
  return parts.some((part) => (part ?? "").toLowerCase().includes(needle));
}

export function MemoriesPage() {
  const { api, refreshDashboard, toast } = useAppStore();
  const [forest, setForest] = useState<MemoryForest>(EMPTY_FOREST);
  const [query, setQuery] = useState("");
  const [scopeFilter, setScopeFilter] = useState("all");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [reloadKey, setReloadKey] = useState(0);
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<Memory | null>(null);
  const [form, setForm] = useState<MemoryForm>(() => emptyForm());
  const [fieldErrors, setFieldErrors] = useState<Partial<Record<MemoryField, string>>>({});
  const [saving, setSaving] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<Memory | null>(null);
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [nodeBusy, setNodeBusy] = useState<string | null>(null);
  const requestRef = useRef(0);

  useEffect(() => {
    const request = ++requestRef.current;
    setLoading(true);
    setError(null);
    api
      .GetMemoryForest()
      .then((result) => {
        if (request !== requestRef.current) return;
        setForest(result ?? EMPTY_FOREST);
      })
      .catch((caught) => {
        if (request !== requestRef.current) return;
        setForest(EMPTY_FOREST);
        setError(errorMessage(caught));
      })
      .finally(() => {
        if (request === requestRef.current) setLoading(false);
      });
  }, [api, reloadKey]);

  // Auto refresh when background consolidation creates/updates memory nodes.
  useEffect(() => {
    let timer: number | null = null;
    const off = api.subscribe((event) => {
      if (!event.type?.startsWith("memory.")) return;
      if (timer != null) window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        timer = null;
        setReloadKey((value) => value + 1);
      }, 400);
    });
    return () => {
      off();
      if (timer != null) window.clearTimeout(timer);
    };
  }, [api]);

  const trees = forest.trees ?? [];
  const other = forest.other ?? [];

  const scopeOptions = useMemo(
    () => trees.map((tree) => ({ key: scopeKey(tree), label: tree.title })),
    [trees],
  );

  useEffect(() => {
    if (scopeFilter !== "all" && scopeOptions.length > 0 && !scopeOptions.some((item) => item.key === scopeFilter)) {
      setScopeFilter("all");
    }
  }, [scopeFilter, scopeOptions]);

  const visibleTrees = useMemo(() => {
    const needle = query.trim();
    return trees.filter((tree) => {
      if (scopeFilter !== "all" && scopeKey(tree) !== scopeFilter) return false;
      return treeMatches(tree, needle);
    });
  }, [trees, scopeFilter, query]);

  const visibleOther = useMemo(() => {
    if (scopeFilter !== "all" && !scopeFilter.startsWith("legacy:")) return [];
    const needle = query.trim().toLowerCase();
    return other.filter((item) => !needle || `${item.title} ${item.content}`.toLowerCase().includes(needle));
  }, [other, query, scopeFilter]);

  const factCount = useMemo(() => {
    let total = 0;
    for (const tree of visibleTrees) for (const topic of tree.topics ?? []) total += (topic.facts ?? []).length;
    return total;
  }, [visibleTrees]);

  const knownSourceTypes = useMemo(() => {
    const known = [...SOURCE_OPTIONS];
    if (form.sourceType && !known.includes(form.sourceType)) known.push(form.sourceType);
    return known;
  }, [form.sourceType]);

  const topicsForForm = useMemo(() => topicOptions(form.memoryType), [form.memoryType]);

  const updateForm = <K extends keyof MemoryForm>(key: K, value: MemoryForm[K]) => {
    setForm((prev) => ({ ...prev, [key]: value }));
    setFieldErrors((prev) => ({ ...prev, [key]: undefined, form: undefined }));
  };

  const setMemoryType = (type: MemoryType) => {
    setForm((prev) => ({
      ...prev,
      memoryType: type,
      topicKey: defaultTopicFor(type),
      scopeId: type === MemoryType.MemoryUser ? "" : prev.scopeId,
    }));
    setFieldErrors((prev) => ({ ...prev, form: undefined }));
  };

  const openCreate = () => {
    setEditing(null);
    setForm(emptyForm());
    setFieldErrors({});
    setModalOpen(true);
  };

  const openEdit = (memory: Memory) => {
    setEditing(memory);
    setForm(formFromMemory(memory));
    setFieldErrors({});
    setModalOpen(true);
  };

  const validate = (): Partial<Record<MemoryField, string>> => {
    const next: Partial<Record<MemoryField, string>> = {};
    if (!form.title.trim()) next.title = "请填写记忆标题。";
    if (!form.content.trim()) next.content = "请填写记忆内容。";
    if (!form.sourceType.trim()) next.sourceType = "请选择记忆来源类型。";
    if (form.importance < 0 || form.importance > 5) next.form = "重要性必须在 0 到 5 之间。";
    return next;
  };

  const submitForm = async () => {
    if (saving) return;
    const found = validate();
    setFieldErrors(found);
    if (Object.keys(found).length > 0) return;
    setSaving(true);
    try {
      const input: MemoryInput = {
        ...(editing ? { id: editing.id } : {}),
        memory_type: form.memoryType,
        topic_key: form.topicKey.trim() || undefined,
        ...(editing?.subject_key ? { subject_key: editing.subject_key } : {}),
        scope_id: form.scopeId.trim() || undefined,
        title: form.title.trim(),
        content: form.content.trim(),
        source_type: form.sourceType.trim(),
        source_id: form.sourceId.trim() || undefined,
        importance: form.importance,
        status: form.status,
        ...(editing?.valid_until ? { valid_until: editing.valid_until } : {}),
      };
      const saved = editing ? await api.UpdateMemory(input) : await api.CreateMemory(input);
      if (!saved) throw new Error("记忆保存失败，请稍后重试。");
      await refreshDashboard(true);
      setReloadKey((value) => value + 1);
      setModalOpen(false);
      toast("success", editing ? "记忆已更新，摘要将自动重建" : "记忆已收录，摘要将自动重建");
    } catch (caught) {
      const message = errorMessage(caught);
      setFieldErrors((prev) => ({ ...prev, form: message }));
      toast("error", message);
    } finally {
      setSaving(false);
    }
  };

  const confirmDelete = async () => {
    if (!deleteTarget || deleteBusy) return;
    setDeleteBusy(true);
    try {
      await api.DeleteMemory(deleteTarget.id);
      await refreshDashboard(true);
      setReloadKey((value) => value + 1);
      toast("success", "记忆已删除");
      setDeleteTarget(null);
    } catch (caught) {
      toast("error", errorMessage(caught));
    } finally {
      setDeleteBusy(false);
    }
  };

  const updateNode = async (node: MemoryNode, patch: { status?: string; pinned?: boolean }, message: string) => {
    if (nodeBusy) return;
    setNodeBusy(node.id);
    try {
      await api.UpdateMemoryNode(node.id, patch.status ?? node.status, patch.pinned ?? node.pinned);
      setReloadKey((value) => value + 1);
      await refreshDashboard(true);
      toast("success", message);
    } catch (caught) {
      toast("error", errorMessage(caught));
    } finally {
      setNodeBusy(null);
    }
  };

  const rebuildNode = async (node: MemoryNode) => {
    if (nodeBusy) return;
    setNodeBusy(node.id);
    try {
      await api.RebuildMemoryNode(node.id);
      setReloadKey((value) => value + 1);
      toast("info", "已排队重建摘要，完成后会自动刷新");
    } catch (caught) {
      toast("error", errorMessage(caught));
    } finally {
      setNodeBusy(null);
    }
  };

  const activeFilters = Boolean(query.trim() || scopeFilter !== "all" || !loading);
  const clearFilters = () => {
    setQuery("");
    setScopeFilter("all");
  };

  const scopeBadge = (tree: MemoryTree) =>
    tree.scope_type === "user" ? "用户画像" : tree.scope_id ? `项目 · ${tree.scope_id}` : "项目 · 全局";

  const renderNodeActions = (node: MemoryNode, archived: boolean) => (
    <div className="memory-node__actions">
      <button
        type="button"
        className={cx("icon-btn icon-btn--small", node.pinned && "is-active")}
        aria-label={node.pinned ? `解锁摘要 ${node.title}` : `锁定摘要 ${node.title}`}
        title={node.pinned ? "已锁定（自动汇总不改写）" : "锁定摘要（不被自动改写）"}
        disabled={nodeBusy === node.id}
        onClick={() =>
          void updateNode(
            node,
            { pinned: !node.pinned },
            node.pinned ? "已解除摘要锁定" : "已锁定摘要，自动汇总不会覆盖它",
          )
        }
      >
        {node.pinned ? <LockOpen size={14} aria-hidden="true" /> : <Lock size={14} aria-hidden="true" />}
      </button>
      <button
        type="button"
        className="icon-btn icon-btn--small"
        aria-label={`重建摘要 ${node.title}`}
        title="清空并重建这张摘要"
        disabled={nodeBusy === node.id}
        onClick={() => void rebuildNode(node)}
      >
        <RotateCcw size={14} aria-hidden="true" />
      </button>
      <button
        type="button"
        className="icon-btn icon-btn--small"
        aria-label={archived ? `恢复摘要 ${node.title}` : `归档摘要 ${node.title}`}
        title={archived ? "恢复摘要" : "归档摘要（停止注入）"}
        disabled={nodeBusy === node.id}
        onClick={() =>
          void updateNode(
            node,
            { status: archived ? "active" : "archived" },
            archived ? "摘要已恢复" : "摘要已归档，不再注入",
          )
        }
      >
        <Archive size={14} aria-hidden="true" />
      </button>
    </div>
  );

  const renderTopic = (topic: MemoryTopic, index: number) => {
    const node = topic.node;
    const facts = topic.facts ?? [];
    const archived = node.status === "archived";
    return (
      <article
        key={node.id || `${node.topic_key}-${index}`}
        className={cx("memory-node", archived && "is-archived", node.pinned && "is-pinned")}
      >
        <header className="memory-node__head">
          <div className="memory-node__title">
            <span className="memory-node__eyebrow">L2 · 主题卡</span>
            <h4>{node.title || "未归类"}</h4>
            <div className="memory-node__badges">
              {node.topic_key && <Badge tone="neutral">{node.topic_key}</Badge>}
              {node.dirty && <Badge tone="warning">重建中</Badge>}
              {node.pinned && <Badge tone="info">已锁定</Badge>}
              {archived && <Badge tone="neutral">已归档</Badge>}
              <span className="memory-node__count">{facts.length} 条事实</span>
            </div>
          </div>
          {renderNodeActions(node, archived)}
        </header>
        <p className={cx("memory-node__summary", !node.summary && "is-empty")}>
          {node.summary || (node.dirty ? "摘要正在后台重建，完成前不会注入。" : "暂无摘要，点“重建摘要”生成。")}
        </p>
        {facts.length > 0 && (
          <ul className="memory-facts">
            {facts.map((fact) => (
              <li key={fact.id} className={cx("memory-fact", fact.status === "archived" && "is-archived")}>
                <div className="memory-fact__main">
                  <div className="memory-fact__title">
                    <span className="memory-node__eyebrow">L1</span>
                    <strong>{fact.title}</strong>
                    {fact.status === "archived" && <Badge tone="neutral">已归档</Badge>}
                  </div>
                  <p>{fact.content}</p>
                </div>
                <div className="memory-fact__meta">
                  <ImportanceStars value={fact.importance} />
                  <span className="memory-fact__source">
                    {SOURCE_LABELS[fact.source_type] ?? fact.source_type}
                    {fact.source_id ? ` · ${fact.source_id.slice(0, 14)}${fact.source_id.length > 14 ? "…" : ""}` : ""}
                  </span>
                  <span title={formatFullTime(fact.updated_at)}>更新于 {formatFullTime(fact.updated_at)}</span>
                </div>
                <div className="memory-fact__actions">
                  <button
                    type="button"
                    className="icon-btn icon-btn--small"
                    aria-label={`编辑记忆 ${fact.title}`}
                    title="编辑事实"
                    onClick={() => openEdit(fact)}
                  >
                    <Pencil size={14} aria-hidden="true" />
                  </button>
                  <button
                    type="button"
                    className="icon-btn icon-btn--small icon-btn--danger"
                    aria-label={`删除记忆 ${fact.title}`}
                    title="删除事实"
                    onClick={() => setDeleteTarget(fact)}
                  >
                    <Trash2 size={14} aria-hidden="true" />
                  </button>
                </div>
              </li>
            ))}
          </ul>
        )}
      </article>
    );
  };

  return (
    <div className="memories-page memory-tree-page">
      <div className="list-toolbar list-toolbar--filters">
        <div className="search-box">
          <Search size={16} aria-hidden="true" />
          <input
            type="search"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            placeholder="搜索画像、主题或事实…"
            aria-label="搜索记忆"
          />
          {query && (
            <button type="button" aria-label="清除记忆搜索" onClick={() => setQuery("")}>
              <X size={15} aria-hidden="true" />
            </button>
          )}
        </div>
        <div className="scope-filter">
          <label htmlFor="memory-scope-filter" className="sr-only">按作用域筛选</label>
          <select
            id="memory-scope-filter"
            value={scopeFilter}
            onChange={(event) => setScopeFilter(event.target.value)}
          >
            <option value="all">全部作用域</option>
            {scopeOptions.map((scope) => (
              <option key={scope.key} value={scope.key}>{scope.label}</option>
            ))}
            {other.length > 0 && <option value="legacy:other">任务/会话记录</option>}
          </select>
        </div>
        <span className="list-count" role="status">
          {loading ? <RefreshCw size={13} className="spin" aria-hidden="true" /> : null}
          {loading ? "加载中…" : `${visibleTrees.length} 个作用域 · ${factCount} 条事实`}
        </span>
        <Button icon={<RefreshCw size={14} />} onClick={() => setReloadKey((value) => value + 1)}>
          刷新
        </Button>
        <Button variant="primary" icon={<Plus size={16} />} onClick={openCreate}>
          新增事实
        </Button>
      </div>

      <div className="memory-tree-hint">
        <Brain size={15} aria-hidden="true" />
        <span>
          自动沉淀已开启时，每一轮只注入作用域画像与相关主题摘要；点开事实可见原文证据。删除或编辑事实后，摘要会自动重建。
        </span>
      </div>

      {error ? (
        <div className="panel">
          <EmptyState
            icon={Brain}
            title="加载失败"
            description={error}
            action={
              <Button icon={<RefreshCw size={14} />} onClick={() => setReloadKey((value) => value + 1)}>
                重新加载
              </Button>
            }
          />
        </div>
      ) : loading && visibleTrees.length === 0 && other.length === 0 ? (
        <div className="memory-tree-skeleton" aria-busy="true" aria-label="正在加载记忆树">
          <div className="memory-skeleton-card"><SkeletonRows count={2} /><span className="skeleton skeleton--block" /></div>
          <div className="memory-skeleton-card"><SkeletonRows count={2} /><span className="skeleton skeleton--block" /></div>
        </div>
      ) : visibleTrees.length === 0 && visibleOther.length === 0 ? (
        <div className="panel">
          <EmptyState
            icon={Brain}
            title={activeFilters ? "未找到匹配的记忆" : "暂无记忆"}
            description={
              activeFilters
                ? undefined
                : "聊几句自然表达偏好或项目约束，YOUYOU 会在后台自动沉淀成分层记忆树。"
            }
            action={
              activeFilters ? (
                <Button onClick={clearFilters}>清除筛选</Button>
              ) : (
                <Button variant="primary" icon={<Plus size={15} />} onClick={openCreate}>新增事实</Button>
              )
            }
          />
        </div>
      ) : (
        <div className="memory-tree" aria-busy={loading}>
          {visibleTrees.map((tree) => {
            const topics = tree.topics ?? [];
            const rootArchived = tree.root.status === "archived";
            return (
              <section key={scopeKey(tree)} className={cx("memory-tree__scope", rootArchived && "is-archived")}>
                <header className="memory-tree__head">
                  <div>
                    <h3>{tree.title}</h3>
                    <div className="memory-node__badges">
                      <Badge tone={tree.scope_type === "user" ? "accent" : "info"}>{scopeBadge(tree)}</Badge>
                      {tree.root.dirty && <Badge tone="warning">画像重建中</Badge>}
                      {tree.root.pinned && <Badge tone="info">画像已锁定</Badge>}
                      {rootArchived && <Badge tone="neutral">画像已归档</Badge>}
                      <span className="memory-node__count">{topics.length} 个主题</span>
                    </div>
                  </div>
                  {renderNodeActions(tree.root, rootArchived)}
                </header>
                <div className={cx("memory-root-card", tree.root.dirty && "is-dirty")}>
                  <div className="memory-node__eyebrow">L3 · 作用域画像</div>
                  <p className={cx("memory-node__summary", !tree.root.summary && "is-empty")}>
                    {tree.root.summary || (tree.root.dirty ? "画像正在后台重建，完成前不会注入。" : "暂无画像摘要。首次沉淀后会自动生成。")}
                  </p>
                </div>
                {topics.length === 0 ? (
                  <p className="memory-tree__empty">这个作用域还没有主题卡。新增事实或完成对话后，后台会自动归类并生成摘要。</p>
                ) : (
                  <div className="memory-topics-grid">
                    {topics.map((topic, index) => renderTopic(topic, index))}
                  </div>
                )}
              </section>
            );
          })}
          {visibleOther.length > 0 && (
            <section className="memory-tree__scope memory-tree__legacy">
              <header className="memory-tree__head">
                <div>
                  <h3>任务与会话记录</h3>
                  <div className="memory-node__badges">
                    <Badge tone="neutral">旧版平铺记录</Badge>
                    <span className="memory-node__count">{visibleOther.length} 条</span>
                  </div>
                </div>
              </header>
              <div className="memory-grid">
                {visibleOther.map((memory) => (
                  <article key={memory.id} className={cx("memory-card", `memory-card--${memory.memory_type}`, memory.status === "archived" && "is-archived")}>
                    <header className="memory-card__head">
                      <div className="memory-card__type">
                        <Badge tone="neutral">{MEMORY_TYPE_LABELS[memory.memory_type] ?? memory.memory_type}</Badge>
                      </div>
                      <ImportanceStars value={memory.importance} />
                    </header>
                    <h3>{memory.title}</h3>
                    <p className="memory-card__content">{memory.content}</p>
                    <footer className="memory-card__footer">
                      <span className="memory-card__access">{SOURCE_LABELS[memory.source_type] ?? memory.source_type}</span>
                      <div className="memory-card__actions">
                        <button type="button" className="icon-btn icon-btn--small" aria-label={`编辑记忆 ${memory.title}`} title="编辑" onClick={() => openEdit(memory)}>
                          <Pencil size={15} aria-hidden="true" />
                        </button>
                        <button type="button" className="icon-btn icon-btn--small icon-btn--danger" aria-label={`删除记忆 ${memory.title}`} title="删除" onClick={() => setDeleteTarget(memory)}>
                          <Trash2 size={15} aria-hidden="true" />
                        </button>
                      </div>
                    </footer>
                  </article>
                ))}
              </div>
            </section>
          )}
        </div>
      )}

      <Modal
        open={modalOpen}
        onClose={() => !saving && setModalOpen(false)}
        title={editing ? "编辑事实" : "新增事实"}
        size="lg"
        busy={saving}
        icon={Brain}
        footer={
          <>
            <Button onClick={() => setModalOpen(false)} disabled={saving}>取消</Button>
            <Button variant="primary" onClick={() => void submitForm()} loading={saving}>
              {editing ? "保存修改" : "保存事实"}
            </Button>
          </>
        }
      >
        <div className="form-grid">
          {fieldErrors.form && (
            <div className="form-span-2">
              <InlineNotice tone="danger" title="保存失败">{fieldErrors.form}</InlineNotice>
            </div>
          )}
          <div className="field form-span-2">
            <label htmlFor="memory-title">标题 <span className="required-mark">*</span></label>
            <input
              id="memory-title"
              data-autofocus
              value={form.title}
              maxLength={160}
              onChange={(event) => updateForm("title", event.target.value)}
              placeholder="输入标题"
              aria-invalid={Boolean(fieldErrors.title) || undefined}
              aria-describedby={fieldErrors.title ? "memory-title-error" : undefined}
            />
            {fieldErrors.title && <p className="field-error" id="memory-title-error" role="alert">{fieldErrors.title}</p>}
          </div>
          <div className="field form-span-2">
            <label htmlFor="memory-content">内容 <span className="required-mark">*</span></label>
            <textarea
              id="memory-content"
              rows={5}
              value={form.content}
              maxLength={4000}
              onChange={(event) => updateForm("content", event.target.value)}
              placeholder="输入一条自包含、可复用的事实"
              aria-invalid={Boolean(fieldErrors.content) || undefined}
              aria-describedby={fieldErrors.content ? "memory-content-error" : undefined}
            />
            {fieldErrors.content && <p className="field-error" id="memory-content-error" role="alert">{fieldErrors.content}</p>}
          </div>
          <div className="field">
            <label htmlFor="memory-type">类型</label>
            <select
              id="memory-type"
              value={form.memoryType}
              onChange={(event) => setMemoryType(event.target.value as MemoryType)}
            >
              {Object.entries(MEMORY_TYPE_LABELS).map(([value, label]) => (
                <option key={value} value={value}>{label}</option>
              ))}
            </select>
          </div>
          <div className="field">
            <label htmlFor="memory-topic">主题</label>
            {topicsForForm.length > 0 ? (
              <select
                id="memory-topic"
                value={form.topicKey}
                onChange={(event) => updateForm("topicKey", event.target.value)}
              >
                {topicsForForm.map((topic) => (
                  <option key={topic.key} value={topic.key}>{topic.title}</option>
                ))}
              </select>
            ) : (
              <input id="memory-topic" value="不参与自动记忆树" disabled />
            )}
            <p className="field-hint">不确定性内容请留空或选“其他”，由后台摘要统一整理。</p>
          </div>
          <div className="field">
            <label htmlFor="memory-status">状态</label>
            <select
              id="memory-status"
              value={form.status}
              onChange={(event) => updateForm("status", event.target.value as "active" | "archived")}
            >
              <option value="active">有效</option>
              <option value="archived">已归档</option>
            </select>
          </div>
          <div className="field">
            <label htmlFor="memory-scope">作用域</label>
            <input
              id="memory-scope"
              value={form.scopeId}
              onChange={(event) => updateForm("scopeId", event.target.value)}
              placeholder="项目 ID，例如 Hi"
              aria-describedby="memory-scope-hint"
            />
            <p className="field-hint" id="memory-scope-hint">用户记忆全局生效；项目/经验记忆填项目 ID。</p>
          </div>
          <div className="field">
            <label htmlFor="memory-source-type">来源类型</label>
            <select
              id="memory-source-type"
              value={form.sourceType}
              onChange={(event) => updateForm("sourceType", event.target.value)}
              aria-invalid={Boolean(fieldErrors.sourceType) || undefined}
            >
              {knownSourceTypes.map((item) => (
                <option key={item} value={item}>{SOURCE_LABELS[item] ?? item}</option>
              ))}
            </select>
            {fieldErrors.sourceType && <p className="field-error" role="alert">{fieldErrors.sourceType}</p>}
          </div>
          <div className="field">
            <label htmlFor="memory-source-id">来源 ID</label>
            <input
              id="memory-source-id"
              value={form.sourceId}
              onChange={(event) => updateForm("sourceId", event.target.value)}
              placeholder="可选"
            />
          </div>
          <div className="field form-span-2">
            <span className="field-label" id="memory-importance-label">重要性</span>
            <div className="importance-picker" role="radiogroup" aria-labelledby="memory-importance-label">
              {[1, 2, 3, 4, 5].map((star) => (
                <button
                  key={star}
                  type="button"
                  role="radio"
                  aria-checked={form.importance === star}
                  aria-label={`${star} 星，重要性 ${star} / 5`}
                  className={cx("importance-star", star <= form.importance && "is-filled")}
                  onClick={() => updateForm("importance", star)}
                >
                  <Star size={21} fill={star <= form.importance ? "currentColor" : "none"} aria-hidden="true" />
                </button>
              ))}
              <span className="importance-picker__text">{form.importance} / 5</span>
            </div>
            <p className="field-hint">1–5 星。自动沉淀的事实重要性至少为 3。</p>
          </div>
        </div>
      </Modal>

      <ConfirmDialog
        open={deleteTarget !== null}
        onClose={() => !deleteBusy && setDeleteTarget(null)}
        onConfirm={() => void confirmDelete()}
        title="删除这条事实？"
        description={deleteTarget ? `删除「${deleteTarget.title}」，其来源证据、旧版本记录与摘要中的内容都会被清理。` : ""}
        confirmLabel="删除事实"
        busy={deleteBusy}
      />
    </div>
  );
}

function ImportanceStars({ value }: { value: number }) {
  return (
    <span className="importance-stars" role="img" aria-label={`重要性 ${value} / 5`}>
      {[1, 2, 3, 4, 5].map((star) => (
        <Star
          key={star}
          size={13}
          className={star <= value ? "is-filled" : ""}
          fill={star <= value ? "currentColor" : "none"}
          aria-hidden="true"
        />
      ))}
    </span>
  );
}
