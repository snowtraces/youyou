import { useEffect, useMemo, useRef, useState } from "react";
import {
  Brain,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Star,
  Trash2,
  X,
} from "lucide-react";
import {
  MEMORY_TYPE_LABELS,
  MemoryType,
  type Memory,
  type MemoryFilter,
  type MemoryInput,
} from "../api/types";
import { Badge, Button, ConfirmDialog, EmptyState, InlineNotice, Modal, SkeletonRows } from "../components/ui";
import { cx, errorMessage, formatFullTime, formatAgo } from "../lib/format";
import { useAppStore } from "../store/AppStore";

const TYPE_FILTERS: Array<{ key: string; label: string }> = [
  { key: "all", label: "全部" },
  { key: MemoryType.MemoryUser, label: "用户" },
  { key: MemoryType.MemoryProject, label: "项目" },
  { key: MemoryType.MemoryTask, label: "任务" },
  { key: MemoryType.MemorySession, label: "会话" },
  { key: MemoryType.MemoryExperience, label: "经验" },
];

const SOURCE_TYPES = [
  { value: "user_explicit", label: "用户明确说明" },
  { value: "conversation", label: "对话" },
  { value: "task", label: "任务" },
  { value: "file", label: "文件" },
  { value: "reflection", label: "反思总结" },
  { value: "manual", label: "手动录入" },
];

interface MemoryForm {
  title: string;
  content: string;
  memoryType: MemoryType;
  scopeId: string;
  sourceType: string;
  sourceId: string;
  importance: number;
  status: "active" | "archived";
}

type MemoryField = "title" | "content" | "sourceType" | "form";

function emptyForm(): MemoryForm {
  return {
    title: "",
    content: "",
    memoryType: MemoryType.MemoryProject,
    scopeId: "",
    sourceType: "user_explicit",
    sourceId: "",
    importance: 3,
    status: "active",
  };
}

function formFromMemory(memory: Memory): MemoryForm {
  return {
    title: memory.title,
    content: memory.content,
    memoryType: memory.memory_type,
    scopeId: memory.scope_id ?? "",
    sourceType: memory.source_type,
    sourceId: memory.source_id ?? "",
    importance: memory.importance,
    status: memory.status === "archived" ? "archived" : "active",
  };
}

export function MemoriesPage() {
  const { api, snapshot, refreshDashboard, toast } = useAppStore();
  const [query, setQuery] = useState("");
  const [debouncedQuery, setDebouncedQuery] = useState("");
  const [typeFilter, setTypeFilter] = useState("all");
  const [scopeFilter, setScopeFilter] = useState("all");
  const [items, setItems] = useState<Memory[]>([]);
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
  const requestRef = useRef(0);

  useEffect(() => {
    const timer = window.setTimeout(() => setDebouncedQuery(query), 240);
    return () => window.clearTimeout(timer);
  }, [query]);

  const scopeOptions = useMemo(() => {
    const values = new Set<string>();
    for (const memory of [...(snapshot?.memories ?? []), ...items]) {
      if (memory.scope_id) values.add(memory.scope_id);
    }
    return [...values].sort((a, b) => a.localeCompare(b, "zh-CN"));
  }, [snapshot?.memories, items]);

  useEffect(() => {
    // Preserve an explicit scope filter if a refresh created a new scope.
    if (scopeFilter !== "all" && scopeOptions.length > 0 && !scopeOptions.includes(scopeFilter)) {
      setScopeFilter("all");
    }
  }, [scopeFilter, scopeOptions]);

  useEffect(() => {
    const request = ++requestRef.current;
    setLoading(true);
    setError(null);
    setItems([]);
    const filter: MemoryFilter = {
      query: debouncedQuery.trim() || undefined,
      memory_type: typeFilter === "all" ? undefined : (typeFilter as MemoryType),
      scope_id: scopeFilter === "all" ? undefined : scopeFilter,
      status: "all",
      limit: 100,
    };
    api
      .ListMemories(filter)
      .then((result) => {
        if (request !== requestRef.current) return;
        setItems(result ?? []);
      })
      .catch((caught) => {
        if (request !== requestRef.current) return;
        setItems([]);
        setError(errorMessage(caught));
      })
      .finally(() => {
        if (request === requestRef.current) setLoading(false);
      });
  }, [api, debouncedQuery, typeFilter, scopeFilter, reloadKey]);

  const knownSourceTypes = useMemo(() => {
    const known = [...SOURCE_TYPES];
    if (!known.some((item) => item.value === form.sourceType)) {
      known.push({ value: form.sourceType, label: form.sourceType });
    }
    return known;
  }, [form.sourceType]);

  const updateForm = <K extends keyof MemoryForm>(key: K, value: MemoryForm[K]) => {
    setForm((prev) => ({ ...prev, [key]: value }));
    setFieldErrors((prev) => ({ ...prev, [key]: undefined, form: undefined }));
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
      toast("success", editing ? "记忆已更新" : "记忆已收录");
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

  const activeFilters = Boolean(query.trim() || typeFilter !== "all" || scopeFilter !== "all");
  const clearFilters = () => {
    setQuery("");
    setDebouncedQuery("");
    setTypeFilter("all");
    setScopeFilter("all");
  };

  return (
    <div className="memories-page">
      <div className="list-toolbar list-toolbar--filters">
        <div className="search-box">
          <Search size={16} aria-hidden="true" />
          <input
            type="search"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            placeholder="搜索标题、内容或作用域…"
            aria-label="搜索记忆"
          />
          {query && (
            <button type="button" aria-label="清除记忆搜索" onClick={() => setQuery("")}>
              <X size={15} aria-hidden="true" />
            </button>
          )}
        </div>
        <div className="filter-pills" role="group" aria-label="按记忆类型筛选">
          {TYPE_FILTERS.map((item) => (
            <button
              key={item.key}
              type="button"
              className={cx("filter-pill", typeFilter === item.key && "is-active")}
              aria-pressed={typeFilter === item.key}
              onClick={() => setTypeFilter(item.key)}
            >
              {item.label}
            </button>
          ))}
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
              <option key={scope} value={scope}>{scope}</option>
            ))}
          </select>
        </div>
        <span className="list-count" role="status">
          {loading ? <RefreshCw size={13} className="spin" aria-hidden="true" /> : null}
          {loading ? "筛选中…" : `${items.length} 条记忆`}
        </span>
        <Button variant="primary" icon={<Plus size={16} />} onClick={openCreate}>
          新增记忆
        </Button>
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
      ) : loading ? (
        <div className="memory-skeleton-grid" aria-busy="true" aria-label="正在加载记忆">
          {Array.from({ length: 4 }).map((_, index) => (
            <div className="memory-skeleton-card" key={index}>
              <SkeletonRows count={1} />
              <span className="skeleton skeleton--line" />
              <span className="skeleton skeleton--block" />
            </div>
          ))}
        </div>
      ) : items.length === 0 ? (
        <div className="panel">
          <EmptyState
            icon={Brain}
            title={activeFilters ? "未找到记忆" : "暂无记忆"}
            action={
              activeFilters ? (
                <Button onClick={clearFilters}>清除筛选</Button>
              ) : (
                <Button variant="primary" icon={<Plus size={15} />} onClick={openCreate}>新增记忆</Button>
              )
            }
          />
        </div>
      ) : (
        <div className="memory-grid" aria-busy={loading}>
          {items.map((memory) => (
            <article key={memory.id} className={cx("memory-card", `memory-card--${memory.memory_type}`, memory.status === "archived" && "is-archived")}>
              <header className="memory-card__head">
                <div className="memory-card__type">
                  <Badge tone={memory.memory_type === "experience" ? "accent" : memory.memory_type === "project" ? "info" : "neutral"}>
                    {MEMORY_TYPE_LABELS[memory.memory_type] ?? memory.memory_type}
                  </Badge>
                  {memory.status === "archived" && <Badge tone="neutral">已归档</Badge>}
                </div>
                <ImportanceStars value={memory.importance} />
              </header>
              <h3>{memory.title}</h3>
              <p className="memory-card__content">{memory.content}</p>
              <dl className="memory-card__facts">
                {memory.scope_id && (
                  <div>
                    <dt>作用域</dt>
                    <dd><code>{memory.scope_id}</code></dd>
                  </div>
                )}
                <div>
                  <dt>来源</dt>
                  <dd>{memory.source_type}{memory.source_id ? ` · ${memory.source_id}` : ""}</dd>
                </div>
                <div>
                  <dt>更新</dt>
                  <dd title={formatFullTime(memory.updated_at)}>{formatAgo(memory.updated_at)}</dd>
                </div>
              </dl>
              <footer className="memory-card__footer">
                <span className="memory-card__access">被引用 {memory.access_count} 次</span>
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
      )}

      <Modal
        open={modalOpen}
        onClose={() => !saving && setModalOpen(false)}
        title={editing ? "编辑记忆" : "新增记忆"}
        size="lg"
        busy={saving}
        icon={Brain}
        footer={
          <>
            <Button onClick={() => setModalOpen(false)} disabled={saving}>取消</Button>
            <Button variant="primary" onClick={() => void submitForm()} loading={saving}>
              {editing ? "保存修改" : "保存记忆"}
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
              placeholder="输入内容"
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
              onChange={(event) => updateForm("memoryType", event.target.value as MemoryType)}
            >
              {Object.entries(MEMORY_TYPE_LABELS).map(([value, label]) => (
                <option key={value} value={value}>{label}</option>
              ))}
            </select>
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
              placeholder="例如 youyou 或 conv-weekly"
              aria-describedby="memory-scope-hint"
            />
            <p className="field-hint" id="memory-scope-hint">留空表示全局。</p>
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
                <option key={item.value} value={item.value}>{item.label}</option>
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
            <p className="field-hint">1–5 星。</p>
          </div>
        </div>
      </Modal>

      <ConfirmDialog
        open={deleteTarget !== null}
        onClose={() => !deleteBusy && setDeleteTarget(null)}
        onConfirm={() => void confirmDelete()}
        title="删除这条记忆？"
        description={deleteTarget ? `删除「${deleteTarget.title}」，无法恢复。` : ""}
        confirmLabel="删除记忆"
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
