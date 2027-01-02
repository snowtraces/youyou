import { useCallback, useEffect, useState } from "react";
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  Copy,
  Cpu,
  Database,
  Download,
  Folder,
  Lock,
  Mic,
  Pencil,
  Plus,
  RefreshCw,
  ShieldAlert,
  Trash2,
  Wifi,
  X,
} from "lucide-react";
import {
  CUA_PERMISSION_MODE_OPTIONS,
  CUAPermissionMode,
  PERMISSION_MODE_OPTIONS,
  PermissionMode,
  type AppSettings,
  type DetectedProxy,
  type ModelConfig,
  type ModelConfigInput,
  type SettingsTab,
  type VoiceStatus,
} from "../api/types";
import { api } from "../api/client";
import {
  Badge,
  Button,
  ConfirmDialog,
  EmptyState,
  InlineNotice,
  Modal,
  SkeletonRows,
  Switch,
} from "../components/ui";
import { BrandMark } from "../components/Shell";
import { CUAControlCard } from "../components/CUAControlCard";
import {
  copyText,
  cx,
  errorMessage,
  formatBytes,
  formatFullTime,
} from "../lib/format";
import { useAppStore } from "../store/AppStore";
import { MemoriesPage } from "./MemoriesPage";
import { ToolsPage } from "./ToolsPage";

const SETTINGS_SECTIONS: Array<{
  id: SettingsTab;
  label: string;
}> = [
  { id: "models", label: "模型配置" },
  { id: "security", label: "安全与权限" },
  { id: "network", label: "网络代理" },
  { id: "voice", label: "语音输入" },
  { id: "memories", label: "记忆" },
  { id: "tools", label: "工具" },
  { id: "appearance", label: "外观" },
  { id: "about", label: "关于" },
];

export function SettingsPage() {
  const { route, navigate } = useAppStore();
  const activeTab: SettingsTab = SETTINGS_SECTIONS.some((section) => section.id === route.settingsTab)
    ? (route.settingsTab as SettingsTab)
    : "models";

  return (
    <div className="settings-page">
      <nav className="settings-nav" aria-label="设置分区">
        <div className="settings-nav__list">
          {SETTINGS_SECTIONS.map((section) => {
            const active = activeTab === section.id;
            return (
              <button
                key={section.id}
                type="button"
                className={cx("settings-nav__item", active && "is-active")}
                aria-current={active ? "page" : undefined}
                onClick={() => navigate("settings", { settingsTab: section.id })}
              >
                <strong>{section.label}</strong>
              </button>
            );
          })}
        </div>
      </nav>

      <section className="settings-content" aria-label="设置内容">
        {activeTab === "models" && <ModelsPanel />}
        {activeTab === "security" && <SecurityPanel />}
        {activeTab === "network" && <NetworkProxyPanel />}
        {activeTab === "voice" && <VoicePanel />}
        {activeTab === "memories" && <MemoriesPage />}
        {activeTab === "tools" && <ToolsPage />}
        {activeTab === "appearance" && <AppearancePanel />}
        {activeTab === "about" && <AboutPanel />}
      </section>
    </div>
  );
}

// ---------------------------------------------------------------------------
// Models
// ---------------------------------------------------------------------------

interface ModelFormState {
  name: string;
  baseUrl: string;
  model: string;
  apiKey: string;
  clearApiKey: boolean;
  supportsTools: boolean;
  temperature: string;
  maxTokens: string;
  isDefault: boolean;
}

type ModelField = "name" | "baseUrl" | "model" | "apiKey" | "temperature" | "maxTokens" | "form";

const EMPTY_MODEL_FORM: ModelFormState = {
  name: "",
  baseUrl: "",
  model: "",
  apiKey: "",
  clearApiKey: false,
  supportsTools: true,
  temperature: "0.3",
  maxTokens: "4096",
  isDefault: false,
};

interface TestResult {
  status: "loading" | "success" | "error";
  text: string;
}

function ModelsPanel() {
  const { api, snapshot, refreshDashboard, toast } = useAppStore();
  const models = snapshot?.models ?? [];
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<ModelConfig | null>(null);
  const [form, setForm] = useState<ModelFormState>(EMPTY_MODEL_FORM);
  const [errors, setErrors] = useState<Partial<Record<ModelField, string>>>({});
  const [saving, setSaving] = useState(false);
  const [defaultBusy, setDefaultBusy] = useState<string | null>(null);
  const [testingId, setTestingId] = useState<string | null>(null);
  const [testResults, setTestResults] = useState<Record<string, TestResult>>({});
  const [deleteTarget, setDeleteTarget] = useState<ModelConfig | null>(null);
  const [deleteBusy, setDeleteBusy] = useState(false);

  const updateForm = <K extends keyof ModelFormState>(key: K, value: ModelFormState[K]) => {
    setForm((prev) => ({ ...prev, [key]: value }));
    setErrors((prev) => ({ ...prev, [key]: undefined, form: undefined }));
  };

  const openCreate = () => {
    setEditing(null);
    setForm(EMPTY_MODEL_FORM);
    setErrors({});
    setModalOpen(true);
  };

  const openEdit = (model: ModelConfig) => {
    setEditing(model);
    setForm({
      name: model.name,
      baseUrl: model.base_url,
      model: model.model,
      apiKey: "",
      clearApiKey: false,
      supportsTools: model.supports_tools,
      temperature: String(model.temperature),
      maxTokens: String(model.max_tokens),
      isDefault: model.is_default,
    });
    setErrors({});
    setModalOpen(true);
  };

  const validate = (): Partial<Record<ModelField, string>> => {
    const next: Partial<Record<ModelField, string>> = {};
    if (!form.name.trim()) next.name = "请填写模型配置名称。";
    if (!form.model.trim()) next.model = "请填写模型名称。";
    let validUrl = false;
    try {
      const parsed = new URL(form.baseUrl.trim());
      validUrl = (parsed.protocol === "http:" || parsed.protocol === "https:") && Boolean(parsed.host);
    } catch {
      validUrl = false;
    }
    if (!form.baseUrl.trim()) next.baseUrl = "请填写 Base URL。";
    else if (!validUrl) next.baseUrl = "Base URL 必须是合法的 http(s) 地址。";
    const temperature = Number(form.temperature);
    if (form.temperature.trim() === "" || !Number.isFinite(temperature) || temperature < 0 || temperature > 2) {
      next.temperature = "temperature 必须在 0 到 2 之间。";
    }
    const maxTokens = Number(form.maxTokens);
    if (!Number.isInteger(maxTokens) || maxTokens < 16 || maxTokens > 200000) {
      next.maxTokens = "max tokens 必须是 16 到 200000 之间的整数。";
    }
    return next;
  };

  const submit = async () => {
    if (saving) return;
    const nextErrors = validate();
    setErrors(nextErrors);
    if (Object.keys(nextErrors).length > 0) return;
    setSaving(true);
    try {
      const apiKey = form.apiKey.trim();
      const payload: ModelConfigInput = {
        ...(editing ? { id: editing.id } : {}),
        name: form.name.trim(),
        provider: "openai-compatible",
        base_url: form.baseUrl.trim(),
        model: form.model.trim(),
        ...(apiKey ? { api_key: apiKey } : {}),
        clear_api_key: editing ? !apiKey && form.clearApiKey : false,
        is_default: editing ? editing.is_default || form.isDefault : form.isDefault,
        supports_tools: form.supportsTools,
        temperature: Number(form.temperature),
        max_tokens: Number(form.maxTokens),
      };
      const saved = await api.SaveModel(payload);
      if (!saved) throw new Error("模型配置保存失败，请稍后重试。");
      // Drop the plaintext key from component state immediately after saving.
      setForm({ ...form, apiKey: "", clearApiKey: false });
      await refreshDashboard(true);
      setModalOpen(false);
      toast("success", editing ? "模型配置已更新" : "模型配置已添加");
    } catch (caught) {
      const message = errorMessage(caught);
      setErrors({ form: message });
      toast("error", message);
    } finally {
      setSaving(false);
    }
  };

  const makeDefault = async (model: ModelConfig) => {
    if (defaultBusy) return;
    setDefaultBusy(model.id);
    try {
      await api.SetDefaultModel(model.id);
      await refreshDashboard(true);
      toast("success", `已将「${model.name}」设为默认模型`);
    } catch (caught) {
      toast("error", errorMessage(caught));
    } finally {
      setDefaultBusy(null);
    }
  };

  const testConnection = async (model: ModelConfig) => {
    if (testingId) return;
    setTestingId(model.id);
    setTestResults((prev) => ({ ...prev, [model.id]: { status: "loading", text: "正在发送一条最小请求，请稍候…" } }));
    try {
      const reply = await api.TestModel(model.id);
      setTestResults((prev) => ({
        ...prev,
        [model.id]: { status: "success", text: reply || "连接成功，模型返回了空回复。" },
      }));
      toast("success", `「${model.name}」连接测试成功`);
    } catch (caught) {
      const message = errorMessage(caught);
      setTestResults((prev) => ({ ...prev, [model.id]: { status: "error", text: message } }));
      toast("error", message);
    } finally {
      setTestingId(null);
    }
  };

  const confirmDelete = async () => {
    if (!deleteTarget || deleteBusy) return;
    setDeleteBusy(true);
    try {
      await api.DeleteModel(deleteTarget.id);
      await refreshDashboard(true);
      setTestResults((prev) => {
        const next = { ...prev };
        delete next[deleteTarget.id];
        return next;
      });
      toast("success", `已删除模型配置「${deleteTarget.name}」`);
      setDeleteTarget(null);
    } catch (caught) {
      toast("error", errorMessage(caught));
    } finally {
      setDeleteBusy(false);
    }
  };

  return (
    <div className="settings-panel">
      <div className="settings-panel__bar">
        <div>
          <span className="muted-note">{models.length} 个模型配置 · {models.filter((item) => item.is_default).length} 个默认</span>
        </div>
        <Button variant="primary" icon={<Plus size={16} />} onClick={openCreate}>新增模型</Button>
      </div>

      {models.length === 0 ? (
        <div className="settings-card">
          <EmptyState
            icon={Cpu}
            title="暂无模型配置"
            action={<Button variant="primary" icon={<Plus size={15} />} onClick={openCreate}>新增模型</Button>}
          />
        </div>
      ) : (
        <div className="model-list">
          {models.map((model) => {
            const testResult = testResults[model.id];
            const testing = testingId === model.id;
            return (
              <article key={model.id} className={cx("settings-card model-card", model.is_default && "is-default")}>
                <header className="model-card__head">
                  <div className="model-card__title">
                    <div>
                      <h3>{model.name}</h3>
                      <div className="model-card__badges">
                        {model.is_default && <Badge tone="accent">默认模型</Badge>}
                        <Badge tone={model.has_api_key ? "success" : "neutral"}>
                          {model.has_api_key ? "已保存 API Key" : "未配置 API Key"}
                        </Badge>
                        {model.supports_tools && <Badge tone="info">支持工具调用</Badge>}
                      </div>
                    </div>
                  </div>
                </header>

                <dl className="model-card__facts">
                  <div>
                    <dt>Base URL</dt>
                    <dd><code>{model.base_url}</code></dd>
                  </div>
                  <div>
                    <dt>模型</dt>
                    <dd><code>{model.model}</code></dd>
                  </div>
                  <div>
                    <dt>提供方</dt>
                    <dd>openai-compatible</dd>
                  </div>
                  <div>
                    <dt>Temperature</dt>
                    <dd>{model.temperature}</dd>
                  </div>
                  <div>
                    <dt>Max tokens</dt>
                    <dd>{model.max_tokens}</dd>
                  </div>
                  <div>
                    <dt>更新于</dt>
                    <dd>{formatFullTime(model.updated_at)}</dd>
                  </div>
                </dl>

                <div className="model-card__actions">
                  <Button
                    size="sm"
                    variant="soft"
                    icon={<Wifi size={14} />}
                    loading={testing}
                    disabled={testingId !== null || !model.has_api_key && !/localhost|127\.0\.0\.1/i.test(model.base_url)}
                    onClick={() => void testConnection(model)}
                    title={!model.has_api_key && !/localhost|127\.0\.0\.1/i.test(model.base_url) ? "请先编辑配置并保存 API Key" : undefined}
                  >
                    测试连接
                  </Button>
                  {!model.is_default && (
                    <Button
                      size="sm"
                      variant="ghost"
                      icon={<Check size={14} />}
                      loading={defaultBusy === model.id}
                      disabled={defaultBusy !== null}
                      onClick={() => void makeDefault(model)}
                    >
                      设为默认
                    </Button>
                  )}
                  <span className="model-card__actions-spacer" />
                  <button
                    type="button"
                    className="icon-btn icon-btn--small"
                    aria-label={`编辑模型 ${model.name}`}
                    title="编辑"
                    onClick={() => openEdit(model)}
                  >
                    <Pencil size={15} aria-hidden="true" />
                  </button>
                  <button
                    type="button"
                    className="icon-btn icon-btn--small icon-btn--danger"
                    aria-label={`删除模型 ${model.name}`}
                    title="删除"
                    onClick={() => setDeleteTarget(model)}
                  >
                    <Trash2 size={15} aria-hidden="true" />
                  </button>
                </div>

                {testResult && (
                  <div
                    className={cx("test-result", `test-result--${testResult.status}`)}
                    role={testResult.status === "error" ? "alert" : "status"}
                  >
                    {testResult.status === "loading" ? (
                      <RefreshCw size={15} className="spin" aria-hidden="true" />
                    ) : testResult.status === "success" ? (
                      <CheckCircle2 size={15} aria-hidden="true" />
                    ) : (
                      <AlertTriangle size={15} aria-hidden="true" />
                    )}
                    <div>
                      <strong>{testResult.status === "loading" ? "正在测试连接" : testResult.status === "success" ? "模型回复" : "连接测试失败"}</strong>
                      <p>{testResult.text}</p>
                    </div>
                  </div>
                )}
              </article>
            );
          })}
        </div>
      )}

      <Modal
        open={modalOpen}
        onClose={() => !saving && setModalOpen(false)}
        title={editing ? "编辑模型配置" : "新增模型配置"}
        size="lg"
        busy={saving}
        icon={Cpu}
        footer={
          <>
            <Button onClick={() => setModalOpen(false)} disabled={saving}>取消</Button>
            <Button variant="primary" onClick={() => void submit()} loading={saving}>
              {editing ? "保存修改" : "添加模型"}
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
            <label htmlFor="model-name">配置名称 <span className="required-mark">*</span></label>
            <input
              id="model-name"
              data-autofocus
              value={form.name}
              onChange={(event) => updateForm("name", event.target.value)}
              placeholder="例如：DeepSeek · 日常推理"
              maxLength={80}
              aria-invalid={Boolean(errors.name) || undefined}
            />
            {errors.name && <p className="field-error" role="alert">{errors.name}</p>}
          </div>
          <div className="field">
            <label htmlFor="model-base-url">Base URL <span className="required-mark">*</span></label>
            <input
              id="model-base-url"
              type="url"
              value={form.baseUrl}
              onChange={(event) => updateForm("baseUrl", event.target.value)}
              placeholder="https://api.example.com/v1"
              spellCheck={false}
              aria-invalid={Boolean(errors.baseUrl) || undefined}
            />
            {errors.baseUrl && <p className="field-error" role="alert">{errors.baseUrl}</p>}
          </div>
          <div className="field">
            <label htmlFor="model-name-id">模型名称 <span className="required-mark">*</span></label>
            <input
              id="model-name-id"
              value={form.model}
              onChange={(event) => updateForm("model", event.target.value)}
              placeholder="例如：deepseek-chat"
              spellCheck={false}
              aria-invalid={Boolean(errors.model) || undefined}
            />
            {errors.model && <p className="field-error" role="alert">{errors.model}</p>}
          </div>
          <div className="field form-span-2">
            <label htmlFor="model-api-key">
              API Key
              <span className="label-aside">
                {editing?.has_api_key ? "已保存密钥，留空保持原值" : "尚未保存密钥"}
              </span>
            </label>
            <input
              id="model-api-key"
              type="password"
              autoComplete="new-password"
              value={form.apiKey}
              onChange={(event) => updateForm("apiKey", event.target.value)}
              placeholder={editing?.has_api_key ? "留空则不修改" : "输入 API Key"}
            />
            {editing?.has_api_key && (
              <label className="checkbox-field">
                <input
                  type="checkbox"
                  checked={form.clearApiKey && !form.apiKey.trim()}
                  disabled={Boolean(form.apiKey.trim())}
                  onChange={(event) => updateForm("clearApiKey", event.target.checked)}
                />
                <span>清除已保存的 API Key</span>
              </label>
            )}
          </div>
          <div className="field">
            <label htmlFor="model-temperature">Temperature（0–2）</label>
            <input
              id="model-temperature"
              type="number"
              step="0.1"
              min={0}
              max={2}
              value={form.temperature}
              onChange={(event) => updateForm("temperature", event.target.value)}
              aria-invalid={Boolean(errors.temperature) || undefined}
            />
            {errors.temperature && <p className="field-error" role="alert">{errors.temperature}</p>}
          </div>
          <div className="field">
            <label htmlFor="model-max-tokens">Max tokens（16–200000）</label>
            <input
              id="model-max-tokens"
              type="number"
              min={16}
              max={200000}
              step={1}
              value={form.maxTokens}
              onChange={(event) => updateForm("maxTokens", event.target.value)}
              aria-invalid={Boolean(errors.maxTokens) || undefined}
            />
            {errors.maxTokens && <p className="field-error" role="alert">{errors.maxTokens}</p>}
          </div>
          <div className="form-span-2 switch-row">
            <div>
              <strong>支持工具调用</strong>
            </div>
            <Switch
              checked={form.supportsTools}
              onChange={(next) => updateForm("supportsTools", next)}
              label="支持工具调用"
            />
          </div>
          <div className="form-span-2 switch-row">
            <div><strong>设为默认模型</strong></div>
            <Switch
              checked={editing?.is_default || form.isDefault}
              onChange={(next) => updateForm("isDefault", next)}
              disabled={Boolean(editing?.is_default)}
              label="设为默认模型"
            />
          </div>
        </div>
      </Modal>

      <ConfirmDialog
        open={deleteTarget !== null}
        onClose={() => !deleteBusy && setDeleteTarget(null)}
        onConfirm={() => void confirmDelete()}
        title="删除这个模型配置？"
        description={
          deleteTarget
            ? `「${deleteTarget.name}」及其已保存的 API Key 将被永久移除。使用它的任务需要改用其他模型配置。`
            : ""
        }
        confirmLabel="删除模型配置"
        busy={deleteBusy}
      />
    </div>
  );
}

// ---------------------------------------------------------------------------
// Security
// ---------------------------------------------------------------------------

function cloneSettings(settings: AppSettings): AppSettings {
  return {
    ...settings,
    allowed_directories: [...(settings.allowed_directories ?? [])],
    asr_args: [...(settings.asr_args ?? [])],
  };
}

function SecurityPanel() {
  const { settings, saveSettings } = useAppStore();
  const [draft, setDraft] = useState<AppSettings | null>(() => (settings ? cloneSettings(settings) : null));
  const [dirInput, setDirInput] = useState("");
  const [dirError, setDirError] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [confirmFullOpen, setConfirmFullOpen] = useState<null | "normal" | "cua">(null);

  useEffect(() => {
    if (!draft && settings) setDraft(cloneSettings(settings));
  }, [draft, settings]);

  if (!draft) {
    return <InlineNotice tone="info">正在加载设置…</InlineNotice>;
  }

  const permissionMode: PermissionMode =
    draft.permission_mode || (draft.auto_approve_l2 ? PermissionMode.PermissionModeL2 : PermissionMode.PermissionModeL1);
  const cuaPermissionMode: CUAPermissionMode =
    draft.cua_permission_mode || CUAPermissionMode.CUAPermissionConversation;

  const memoryAutoEnabled = draft.memory_auto_consolidate !== false;
  const normalize = (value: string) => value.trim().replace(/[\\/]+$/, "");
  const extraDirs = draft.allowed_directories ?? [];
  const updateDraft = <K extends keyof AppSettings>(key: K, value: AppSettings[K]) => {
    setDraft((prev) => (prev ? { ...prev, [key]: value } : prev));
    setFormError(null);
    setSaveError(null);
  };

  const addDirectory = () => {
    const raw = dirInput.trim();
    if (!raw) {
      setDirError("请输入要授权的目录路径。");
      return;
    }
    const absolute = /^[A-Za-z]:[\\/]/.test(raw) || raw.startsWith("/") || raw.startsWith("\\\\");
    if (!absolute) {
      setDirError("请输入绝对路径，例如 D:\\Workbench\\notes 或 /home/me/notes。");
      return;
    }
    if (extraDirs.some((dir) => normalize(dir).toLowerCase() === normalize(raw).toLowerCase())) {
      setDirError("这个目录已经在授权列表中。");
      return;
    }
    if (extraDirs.length >= 20) {
      setDirError("额外授权目录最多 20 个。");
      return;
    }
    updateDraft("allowed_directories", [...extraDirs, raw]);
    setDirInput("");
    setDirError(null);
  };

  const removeDirectory = (dir: string) => {
    updateDraft(
      "allowed_directories",
      (draft.allowed_directories ?? []).filter((item) => normalize(item).toLowerCase() !== normalize(dir).toLowerCase()),
    );
  };

  const selectPermissionMode = (next: PermissionMode) => {
    if (next === PermissionMode.PermissionModeFull && permissionMode !== PermissionMode.PermissionModeFull) {
      setConfirmFullOpen("normal");
      return;
    }
    setDraft((prev) =>
      prev ? { ...prev, permission_mode: next, auto_approve_l2: next !== PermissionMode.PermissionModeL1 } : prev,
    );
    setFormError(null);
    setSaveError(null);
  };

  const selectCUAPermissionMode = (next: CUAPermissionMode) => {
    if (next === CUAPermissionMode.CUAPermissionFull && cuaPermissionMode !== CUAPermissionMode.CUAPermissionFull) {
      setConfirmFullOpen("cua");
      return;
    }
    updateDraft("cua_permission_mode", next);
  };

  const save = async () => {
    if (saving) return;
    setSaveError(null);
    setFormError(null);
    const concurrent = Number(draft.max_concurrent_tasks);
    const steps = Number(draft.max_task_steps);
    if (!Number.isInteger(concurrent) || concurrent < 1 || concurrent > 8) {
      setFormError("并发任务数必须是 1 到 8 之间的整数。");
      return;
    }
    if (!Number.isInteger(steps) || steps < 1 || steps > 50) {
      setFormError("最大步骤数必须是 1 到 50 之间的整数。");
      return;
    }
    if (extraDirs.length > 20) {
      setFormError("授权目录数量不能超过 20 个。");
      return;
    }
    setSaving(true);
    try {
      const payload: AppSettings = {
        ...draft,
        allowed_directories: extraDirs,
        workspace_root: settings?.workspace_root ?? draft.workspace_root,
        max_concurrent_tasks: concurrent,
        max_task_steps: steps,
        theme: settings?.theme ?? draft.theme,
      };
      const saved = await saveSettings(payload);
      setDraft(cloneSettings(saved));
    } catch (caught) {
      setSaveError(errorMessage(caught));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="settings-panel">
      <div className="settings-card">
        <div className="card-heading">
          <h3>工作区根目录</h3>
          <Badge tone="neutral" icon={Lock}>只读</Badge>
        </div>
        <div className="readonly-path">
          <Lock size={15} aria-hidden="true" />
          <code>{draft.workspace_root || "尚未设置"}</code>
        </div>
        <p className="card-copy">对话未选择文件夹时，默认绑定此目录下以会话 id 命名的子文件夹。</p>
      </div>

      <div className="settings-card">
        <div className="card-heading">
          <h3>额外授权目录</h3>
          <span className="muted-note">{extraDirs.length} / 20</span>
        </div>
        {extraDirs.length === 0 ? (
          <p className="inline-empty-note"><Folder size={15} aria-hidden="true" /> 暂无额外授权目录</p>
        ) : (
          <ul className="directory-list">
            {extraDirs.map((dir) => (
              <li key={dir}>
                <span className="directory-item__icon"><Folder size={16} aria-hidden="true" /></span>
                <code>{dir}</code>
                <button
                  type="button"
                  className="icon-btn icon-btn--small icon-btn--danger"
                  aria-label={`移除授权目录 ${dir}`}
                  title="移除目录"
                  onClick={() => removeDirectory(dir)}
                >
                  <X size={15} aria-hidden="true" />
                </button>
              </li>
            ))}
          </ul>
        )}
        <div className="directory-add">
          <div className="field">
            <label htmlFor="new-authorized-directory">添加授权目录</label>
            <input
              id="new-authorized-directory"
              value={dirInput}
              onChange={(event) => {
                setDirInput(event.target.value);
                if (dirError) setDirError(null);
              }}
              onKeyDown={(event) => {
                if (event.key === "Enter") {
                  event.preventDefault();
                  addDirectory();
                }
              }}
              placeholder="D:\Workbench\notes 或 /home/me/notes"
              spellCheck={false}
              aria-invalid={Boolean(dirError) || undefined}
              aria-describedby={dirError ? "directory-add-error" : undefined}
            />
          </div>
          <Button icon={<Plus size={15} />} onClick={addDirectory}>添加目录</Button>
        </div>
        {dirError && <p className="field-error" id="directory-add-error" role="alert">{dirError}</p>}
      </div>

      <div className={cx("settings-card", permissionMode === PermissionMode.PermissionModeFull && "settings-card--danger")}>
        <div>
          <h3>普通工具权限</h3>
          <p className="card-copy">选择自动放行的风险等级（L1 ~ L4），或切换为完全权限（不限制目录范围）。高危系统命令在任何模式下均强制逐次审批。</p>
        </div>
        <div className="reason-options" role="radiogroup" aria-label="普通工具权限" style={{ marginTop: 12 }}>
          {PERMISSION_MODE_OPTIONS.map((option) => {
            const active = permissionMode === option.value;
            return (
              <button
                key={option.value}
                type="button"
                role="radio"
                aria-checked={active}
                className={cx("reason-option", active && "is-selected")}
                onClick={() => selectPermissionMode(option.value)}
              >
                {option.label}
              </button>
            );
          })}
        </div>
        <p className="field-hint" style={{ marginTop: 8 }}>
          {PERMISSION_MODE_OPTIONS.find((item) => item.value === permissionMode)?.description}
        </p>
        {permissionMode === PermissionMode.PermissionModeFull && (
          <InlineNotice tone="warning" title="已选择完全权限（保存后生效）">
            普通工具将放行 L1~L4 且不限制目录范围；高危系统命令（格式化、关闭安全防护、凭据访问等）仍强制逐次审批。
          </InlineNotice>
        )}
      </div>

      <div className={cx("settings-card", cuaPermissionMode === CUAPermissionMode.CUAPermissionFull && "settings-card--danger")}>
        <div>
          <h3>CUA 权限（桌面操控 &amp; 浏览器 / Node）</h3>
          <p className="card-copy">统一管理 <code>computer.*</code>、<code>browser.*</code> 与 <code>browser.evaluate</code> 的授权策略。</p>
        </div>
        <div className="reason-options" role="radiogroup" aria-label="CUA 权限" style={{ marginTop: 12 }}>
          {CUA_PERMISSION_MODE_OPTIONS.map((option) => {
            const active = cuaPermissionMode === option.value;
            return (
              <button
                key={option.value}
                type="button"
                role="radio"
                aria-checked={active}
                className={cx("reason-option", active && "is-selected")}
                onClick={() => selectCUAPermissionMode(option.value)}
              >
                {option.label}
              </button>
            );
          })}
        </div>
        <p className="field-hint" style={{ marginTop: 8 }}>
          {CUA_PERMISSION_MODE_OPTIONS.find((item) => item.value === cuaPermissionMode)?.description}
        </p>
        {cuaPermissionMode === CUAPermissionMode.CUAPermissionFull && (
          <InlineNotice tone="warning" title="已选择 CUA 完全权限（保存后生效）">
            桌面与浏览器常规操作（含 <code>browser.evaluate</code>）将跳过审批；全局急停及敏感目标硬阻断（安全桌面/提权窗口/密码框/系统安全快捷键）依然生效。
          </InlineNotice>
        )}
      </div>

      <div className="settings-card">
        <div className="danger-switch-row">
          <div>
            <h3>记忆自动沉淀</h3>
            <p className="card-copy">
              在对话或任务收尾后，后台自动把稳定的偏好、项目约束和已验证经验整理成分层记忆树，无需逐条确认。
              需要额外模型调用（每批抽取与归并最多 2 次，摘要按作用域合并），数据只发送给当前配置的模型提供商，
              结果仅保存在本机；可随时在“记忆”页管理或关闭此开关。
            </p>
          </div>
          <Switch
            checked={memoryAutoEnabled}
            onChange={(next) => updateDraft("memory_auto_consolidate", next)}
            label="记忆自动沉淀"
          />
        </div>
      </div>

      <div className="settings-card">
        <div className="card-heading">
          <h3>执行限制</h3>
        </div>
        <div className="form-grid form-grid--compact">
          <div className="field">
            <label htmlFor="max-concurrent-tasks">并发任务数（1–8）</label>
            <input
              id="max-concurrent-tasks"
              type="number"
              min={1}
              max={8}
              step={1}
              value={draft.max_concurrent_tasks}
              onChange={(event) => updateDraft("max_concurrent_tasks", Number(event.target.value))}
            />
          </div>
          <div className="field">
            <label htmlFor="max-task-steps">单任务最大步骤数（1–50）</label>
            <input
              id="max-task-steps"
              type="number"
              min={1}
              max={50}
              step={1}
              value={draft.max_task_steps}
              onChange={(event) => updateDraft("max_task_steps", Number(event.target.value))}
            />
          </div>
        </div>
      </div>

      {(formError || saveError) && (
        <InlineNotice tone="danger" title="设置未保存">{formError ?? saveError}</InlineNotice>
      )}

      <div className="settings-savebar">
        <div><strong>安全设置</strong></div>
        <Button variant="primary" onClick={() => void save()} loading={saving}>保存安全设置</Button>
      </div>

      <ConfirmDialog
        open={confirmFullOpen !== null}
        onClose={() => setConfirmFullOpen(null)}
        onConfirm={() => {
          if (confirmFullOpen === "normal") {
            setDraft((prev) =>
              prev ? { ...prev, permission_mode: PermissionMode.PermissionModeFull, auto_approve_l2: true } : prev,
            );
          } else if (confirmFullOpen === "cua") {
            updateDraft("cua_permission_mode", CUAPermissionMode.CUAPermissionFull);
          }
          setConfirmFullOpen(null);
        }}
        title={confirmFullOpen === "cua" ? "启用 CUA 完全权限？" : "启用普通工具完全权限？"}
        description={
          confirmFullOpen === "cua"
            ? "桌面与浏览器常规操作（含 browser.evaluate）将跳过审批。"
            : "普通工具将放行 L1~L4，且不再限制工作区/授权目录范围。"
        }
        confirmLabel="启用"
        cancelLabel="取消"
      >
        <ul className="confirm-list">
          {confirmFullOpen === "cua" ? (
            <>
              <li>全局急停开关仍然随时可阻止所有 CUA 写操作。</li>
              <li>安全桌面、提权窗口、密码输入框及系统安全快捷键仍被硬阻断。</li>
              <li>保存安全设置后生效。</li>
            </>
          ) : (
            <>
              <li>任务可读写工作区及额外授权目录之外的普通路径。</li>
              <li>高危系统命令（格式化、关闭防护、凭据访问等）仍强制逐次审批。</li>
              <li>保存安全设置后生效。</li>
            </>
          )}
        </ul>
      </ConfirmDialog>

      <CUAControlCard />
    </div>
  );
}

// ---------------------------------------------------------------------------
// Network Proxy
// ---------------------------------------------------------------------------

function NetworkProxyPanel() {
  const { settings, saveSettings } = useAppStore();
  const [httpProxy, setHttpProxy] = useState(settings?.http_proxy ?? "");
  const [noProxy, setNoProxy] = useState(settings?.no_proxy ?? "");
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [detecting, setDetecting] = useState(false);
  const [detected, setDetected] = useState<DetectedProxy[] | null>(null);
  const [detectError, setDetectError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  useEffect(() => {
    if (!settings) return;
    setHttpProxy(settings.http_proxy ?? "");
    setNoProxy(settings.no_proxy ?? "");
  }, [settings]);

  if (!settings) {
    return <InlineNotice tone="info">正在加载设置…</InlineNotice>;
  }

  const persistProxy = async (nextProxy: string, nextNoProxy: string, message?: string) => {
    if (saving) return;
    setSaving(true);
    setSaveError(null);
    setNotice(null);
    try {
      const payload: AppSettings = {
        ...cloneSettings(settings),
        http_proxy: nextProxy.trim(),
        no_proxy: nextNoProxy.trim(),
      };
      const saved = await saveSettings(payload);
      setHttpProxy(saved.http_proxy ?? "");
      setNoProxy(saved.no_proxy ?? "");
      setNotice(message ?? (saved.http_proxy ? `已保存并启用代理：${saved.http_proxy}` : "已清空代理，改为跟随系统环境变量。"));
    } catch (caught) {
      setSaveError(errorMessage(caught));
    } finally {
      setSaving(false);
    }
  };

  const detectProxies = async () => {
    if (detecting) return;
    setDetecting(true);
    setDetectError(null);
    setNotice(null);
    try {
      const list = (await api.DetectLocalProxies()) ?? [];
      setDetected(list);
      if (list.length === 0) {
        setNotice("未探测到正在监听的常见本地代理（已检查系统代理、环境变量及 Clash/v2rayN 等默认端口）。");
      }
    } catch (caught) {
      setDetectError(errorMessage(caught));
    } finally {
      setDetecting(false);
    }
  };

  return (
    <div className="settings-panel">
      <div className="settings-card">
        <div className="card-heading">
          <h3>网络代理</h3>
          <div style={{ display: "flex", gap: 8, alignItems: "center" }}>
            <Button
              size="sm"
              icon={<RefreshCw size={14} />}
              loading={detecting}
              onClick={() => void detectProxies()}
            >
              探测本地代理
            </Button>
            <Badge tone="neutral" icon={Wifi}>网页工具</Badge>
          </div>
        </div>
        <p className="card-copy">
          用于 <code>web.search</code> 与 <code>web.fetch</code> 访问外网或受限站点。留空时默认跟随系统环境变量
          <code>HTTP_PROXY</code> / <code>HTTPS_PROXY</code>。保存后立即生效，无需重启。
        </p>
        {detectError && <InlineNotice tone="danger" title="探测失败">{detectError}</InlineNotice>}
        {notice && <InlineNotice tone="info" title={notice} />}
        {detected && detected.length > 0 && (
          <div style={{ display: "flex", flexWrap: "wrap", gap: 8, marginBottom: 12 }}>
            {detected.map((item) => {
              const active = httpProxy.trim() === item.url;
              return (
                <Button
                  key={item.url}
                  size="sm"
                  variant={active ? "primary" : "secondary"}
                  loading={saving && active}
                  onClick={() => {
                    setHttpProxy(item.url);
                    void persistProxy(item.url, noProxy, `已一键配置并启用：${item.label}（${item.url}）`);
                  }}
                >
                  {active ? "已启用 · " : "一键启用 · "}
                  {item.label}（{item.url}）
                </Button>
              );
            })}
          </div>
        )}
        <div className="form-grid form-grid--compact">
          <div className="field">
            <label htmlFor="http-proxy-url">代理地址（可选）</label>
            <input
              id="http-proxy-url"
              value={httpProxy}
              onChange={(event) => {
                setHttpProxy(event.target.value);
                setSaveError(null);
              }}
              placeholder="http://127.0.0.1:7890 或 socks5://127.0.0.1:1080"
              spellCheck={false}
            />
          </div>
          <div className="field">
            <label htmlFor="no-proxy-list">绕过代理列表（可选，逗号分隔）</label>
            <input
              id="no-proxy-list"
              value={noProxy}
              onChange={(event) => {
                setNoProxy(event.target.value);
                setSaveError(null);
              }}
              placeholder="localhost,127.0.0.1,.cn"
              spellCheck={false}
            />
          </div>
        </div>
      </div>

      {saveError && <InlineNotice tone="danger" title="设置未保存">{saveError}</InlineNotice>}

      <div className="settings-savebar">
        <div><strong>网络代理</strong></div>
        <div style={{ display: "flex", gap: 8 }}>
          {httpProxy.trim() && (
            <Button variant="secondary" onClick={() => void persistProxy("", noProxy)} disabled={saving}>
              清空代理
            </Button>
          )}
          <Button variant="primary" onClick={() => void persistProxy(httpProxy, noProxy)} loading={saving}>
            保存代理设置
          </Button>
        </div>
      </div>
    </div>
  );
}

// ---------------------------------------------------------------------------
// Voice
// ---------------------------------------------------------------------------

type VoiceProvider = "sensevoice" | "command" | "disabled";

interface VoiceProgress {
  label: string;
  current: number;
  total: number;
  kind?: string;
}

const VOICE_PROVIDERS: Array<{ id: VoiceProvider; title: string; description: string }> = [
  { id: "sensevoice", title: "SenseVoice 本地模型", description: "本机运行，首次使用前需准备资源。" },
  { id: "command", title: "本地命令", description: "调用本地命令，用 {audio} 传入临时 WAV。" },
  { id: "disabled", title: "关闭语音输入", description: "关闭语音输入。" },
];

function VoicePanel() {
  const { api, settings, saveSettings, toast } = useAppStore();
  const initialProvider = (settings?.asr_provider as VoiceProvider) || "sensevoice";
  const [provider, setProvider] = useState<VoiceProvider>(initialProvider);
  const [command, setCommand] = useState(settings?.asr_command ?? "");
  const [argsText, setArgsText] = useState((settings?.asr_args ?? []).join("\n"));
  const [timeoutValue, setTimeoutValue] = useState(String(settings?.asr_timeout_seconds ?? 120));
  const [errors, setErrors] = useState<Partial<Record<"command" | "args" | "timeout", string>>>({});
  const [status, setStatus] = useState<VoiceStatus | null>(null);
  const [statusLoading, setStatusLoading] = useState(true);
  const [statusError, setStatusError] = useState<string | null>(null);
  const [preparing, setPreparing] = useState(false);
  const [progress, setProgress] = useState<VoiceProgress | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);

  const loadStatus = useCallback(async () => {
    setStatusLoading(true);
    setStatusError(null);
    try {
      const next = await api.VoiceStatus();
      setStatus(next);
    } catch (caught) {
      setStatusError(errorMessage(caught));
    } finally {
      setStatusLoading(false);
    }
  }, [api]);

  useEffect(() => {
    void loadStatus();
  }, [loadStatus]);

  useEffect(() => {
    const off = api.subscribe((event) => {
      if (event.type === "voice.progress") {
        const raw = (event.payload?.progress ?? {}) as Record<string, unknown>;
        const total = Number(raw.total);
        const current = Number(raw.current);
        setProgress({
          label: typeof raw.label === "string" && raw.label.trim() ? raw.label : "正在准备资源",
          current: Number.isFinite(current) ? current : 0,
          total: Number.isFinite(total) ? total : -1,
          kind: typeof raw.kind === "string" ? raw.kind : undefined,
        });
        setPreparing(true);
        setActionError(null);
      } else if (event.type === "voice.assets") {
        const payload = event.payload ?? {};
        const nextStatus = payload.status as VoiceStatus | undefined;
        if (nextStatus && typeof nextStatus === "object") setStatus(nextStatus);
        setPreparing(false);
        if (typeof payload.error === "string" && payload.error.trim()) {
          setActionError(payload.error);
          toast("error", payload.error);
        } else {
          setActionError(null);
          setProgress(null);
           toast("success", "语音资源已就绪");
          void loadStatus();
        }
      }
    });
    return off;
  }, [api, loadStatus, toast]);

  const prepareVoice = async () => {
    if (preparing) return;
    setActionError(null);
    setProgress({ label: "正在启动资源准备…", current: 0, total: -1 });
    setPreparing(true);
    try {
      const started = await api.PrepareVoice();
      if (!started) {
        toast("info", "资源准备已在后台进行。");
      }
    } catch (caught) {
      const message = errorMessage(caught);
      setPreparing(false);
      setProgress(null);
      setActionError(message);
      toast("error", message);
    }
  };

  const validate = () => {
    const next: Partial<Record<"command" | "args" | "timeout", string>> = {};
    const seconds = Number(timeoutValue);
    if (!Number.isFinite(seconds) || seconds < 5 || seconds > 1800) {
      next.timeout = "超时须在 5–1800 秒之间。";
    }
    if (provider === "command") {
      if (!command.trim()) next.command = "本地命令不能为空。";
      const args = argsText.split(/\r?\n/).map((line) => line.trim()).filter(Boolean);
      if (!args.some((arg) => arg.includes("{audio}"))) {
        next.args = "至少一个参数需包含 {audio}。";
      }
    }
    return next;
  };

  const save = async () => {
    if (saving || !settings) return;
    const nextErrors = validate();
    setErrors(nextErrors);
    setSaveError(null);
    if (Object.keys(nextErrors).length > 0) return;
    setSaving(true);
    try {
      const args = argsText.split(/\r?\n/).map((line) => line.trim()).filter(Boolean);
      const payload: AppSettings = {
        ...settings,
        asr_provider: provider,
        asr_command: command.trim(),
        asr_args: args,
        asr_timeout_seconds: Number(timeoutValue),
      };
      const saved = await saveSettings(payload);
      setCommand(saved.asr_command ?? "");
      setArgsText((saved.asr_args ?? []).join("\n"));
      setTimeoutValue(String(saved.asr_timeout_seconds ?? 120));
      setProvider((saved.asr_provider as VoiceProvider) || "disabled");
      void loadStatus();
    } catch (caught) {
      setSaveError(errorMessage(caught));
    } finally {
      setSaving(false);
    }
  };

  const statusReadyForProvider = provider === "sensevoice" ? Boolean(status?.model_ready && status?.runtime_ready) : provider === "command" ? true : false;
  const progressKnown = progress && progress.total > 0;
  const progressPercent = progressKnown && progress ? Math.max(0, Math.min(100, Math.round((progress.current / progress.total) * 100))) : null;

  return (
    <div className="settings-panel">
      <div className="settings-card">
        <div className="card-heading">
          <h3>识别方式</h3>
          <Badge tone={provider === "disabled" ? "neutral" : statusReadyForProvider || provider === "command" ? "success" : "warning"}>
            {provider === "disabled" ? "已关闭" : provider === "command" ? "使用本地命令" : status?.model_ready && status?.runtime_ready ? "资源已就绪" : "资源待准备"}
          </Badge>
        </div>
        <div className="provider-options" role="radiogroup" aria-label="语音识别方式">
          {VOICE_PROVIDERS.map((option) => {
            const active = provider === option.id;
            return (
              <button
                key={option.id}
                type="button"
                role="radio"
                aria-checked={active}
                className={cx("provider-option", active && "is-active")}
                onClick={() => {
                  setProvider(option.id);
                  setSaveError(null);
                  setErrors({});
                }}
              >
                <span className="provider-option__radio" aria-hidden="true">{active && <span />}</span>
                <span className="provider-option__body">
                  <strong>{option.title}</strong>
                  <span>{option.description}</span>
                </span>
              </button>
            );
          })}
        </div>
        <p className="field-hint">识别结果只填入输入框。</p>
      </div>

      {provider === "sensevoice" && (
        <div className="settings-card">
          <div className="card-heading">
            <h3>本地资源</h3>
            <button
              type="button"
              className="icon-btn icon-btn--small"
              aria-label="刷新语音资源状态"
              title="刷新状态"
              onClick={() => void loadStatus()}
              disabled={statusLoading}
            >
              <RefreshCw size={14} className={statusLoading ? "spin" : ""} aria-hidden="true" />
            </button>
          </div>

          {statusError ? (
            <InlineNotice
              tone="danger"
              title="无法读取语音资源状态"
              action={<Button size="sm" icon={<RefreshCw size={14} />} onClick={() => void loadStatus()}>重试</Button>}
            >
              {statusError}
            </InlineNotice>
          ) : statusLoading && !status ? (
            <SkeletonRows count={2} />
          ) : status ? (
            <>
              <div className="resource-list">
                <div className={cx("resource-row", status.runtime_ready && "is-ready")}>
                  <div className="resource-row__body">
                    <strong>推理运行库</strong>
                    <span>{status.runtime_ready ? `已校验 · ${formatBytes(status.runtime_bytes)}` : "未就绪"}</span>
                  </div>
                  <Badge tone={status.runtime_ready ? "success" : "warning"} icon={status.runtime_ready ? CheckCircle2 : AlertTriangle}>
                    {status.runtime_ready ? "就绪" : "待准备"}
                  </Badge>
                </div>
                <div className={cx("resource-row", status.model_ready && "is-ready")}>
                  <div className="resource-row__body">
                    <strong>SenseVoice 模型</strong>
                    <span>{status.model_ready ? `已校验 · ${formatBytes(status.model_bytes)}` : "未就绪"}</span>
                  </div>
                  <Badge tone={status.model_ready ? "success" : "warning"} icon={status.model_ready ? CheckCircle2 : AlertTriangle}>
                    {status.model_ready ? "就绪" : "待准备"}
                  </Badge>
                </div>
              </div>
              <dl className="resource-totals">
                <div>
                  <dt>已校验资源</dt>
                  <dd>{formatBytes(status.bytes)}</dd>
                </div>
                <div>
                  <dt>数据目录</dt>
                  <dd><code>{status.data_dir}</code></dd>
                </div>
              </dl>

              {(preparing || progress) && (
                <div className="prepare-progress" role="status" aria-live="polite">
                  <div className="prepare-progress__head">
                    <span>{progress?.label || "正在准备资源"}</span>
                    <strong>{progressPercent !== null ? `${progressPercent}%` : "进行中…"}</strong>
                  </div>
                  <div
                    className={cx("progress-track", progressPercent === null && "is-indeterminate")}
                    role="progressbar"
                    aria-label="语音资源准备进度"
                    aria-valuemin={0}
                    aria-valuemax={100}
                    aria-valuenow={progressPercent ?? undefined}
                  >
                    <span style={progressPercent !== null ? { width: `${progressPercent}%` } : undefined} />
                  </div>
                  <p className="field-hint">
                    {progress && progress.current > 0 ? `${formatBytes(progress.current)} / ${progress.total > 0 ? formatBytes(progress.total) : "计算中"}` : "等待进度…"}
                  </p>
                </div>
              )}

              {actionError && (
                <InlineNotice tone="danger" title="语音资源准备失败">
                  {actionError}
                </InlineNotice>
              )}

              <div className="resource-actions">
                <Button
                  variant="primary"
                  icon={<Download size={15} />}
                  loading={preparing}
                  onClick={() => void prepareVoice()}
                >
                  {preparing ? "正在准备资源…" : status.model_ready && status.runtime_ready ? "重新校验资源" : "准备本地资源"}
                </Button>
              </div>
            </>
          ) : (
            <p className="muted-note">无法读取资源状态。</p>
          )}
        </div>
      )}

      {provider === "command" && (
        <div className="settings-card">
          <div className="card-heading">
            <h3>命令配置</h3>
            <Badge tone="warning" icon={ShieldAlert}>仅使用可信程序</Badge>
          </div>
          <div className="form-grid form-grid--compact">
            <div className="field form-span-2">
              <label htmlFor="voice-command">命令 <span className="required-mark">*</span></label>
              <input
                id="voice-command"
                value={command}
                onChange={(event) => {
                  setCommand(event.target.value);
                  setErrors((prev) => ({ ...prev, command: undefined }));
                }}
                placeholder="例如 C:\Tools\whisper-cli.exe"
                spellCheck={false}
                aria-invalid={Boolean(errors.command) || undefined}
              />
              {errors.command && <p className="field-error" role="alert">{errors.command}</p>}
            </div>
            <div className="field form-span-2">
              <label htmlFor="voice-args">参数（每行一个） <span className="required-mark">*</span></label>
              <textarea
                id="voice-args"
                rows={5}
                value={argsText}
                onChange={(event) => {
                  setArgsText(event.target.value);
                  setErrors((prev) => ({ ...prev, args: undefined }));
                }}
                placeholder={"--model\nmodels/ggml-small.bin\n--file\n{audio}"}
                spellCheck={false}
                className="code-input"
                aria-invalid={Boolean(errors.args) || undefined}
                aria-describedby="voice-args-hint"
              />
              <p className="field-hint" id="voice-args-hint">每行一个参数，至少一项包含 <code>{"{audio}"}</code>。</p>
              {errors.args && <p className="field-error" role="alert">{errors.args}</p>}
            </div>
            <div className="field">
              <label htmlFor="voice-timeout">超时（秒，5–1800）</label>
              <input
                id="voice-timeout"
                type="number"
                min={5}
                max={1800}
                step={1}
                value={timeoutValue}
                onChange={(event) => {
                  setTimeoutValue(event.target.value);
                  setErrors((prev) => ({ ...prev, timeout: undefined }));
                }}
                aria-invalid={Boolean(errors.timeout) || undefined}
              />
              {errors.timeout && <p className="field-error" role="alert">{errors.timeout}</p>}
            </div>
          </div>
        </div>
      )}

      {provider === "disabled" && (
        <div className="settings-card">
          <div className="inline-empty-note">
            <Mic size={16} aria-hidden="true" />
            语音输入已关闭，保存后生效。
          </div>
        </div>
      )}

      {provider !== "disabled" && provider !== "command" && (
        <div className="settings-card settings-card--quiet">
          <div className="card-heading">
            <h3>转写超时</h3>
          </div>
          <div className="field field--narrow">
            <label htmlFor="voice-timeout-sense">超时（秒，5–1800）</label>
            <input
              id="voice-timeout-sense"
              type="number"
              min={5}
              max={1800}
              step={1}
              value={timeoutValue}
              onChange={(event) => {
                setTimeoutValue(event.target.value);
                setErrors((prev) => ({ ...prev, timeout: undefined }));
              }}
              aria-invalid={Boolean(errors.timeout) || undefined}
            />
            {errors.timeout && <p className="field-error" role="alert">{errors.timeout}</p>}
          </div>
        </div>
      )}

      {saveError && <InlineNotice tone="danger" title="设置未保存">{saveError}</InlineNotice>}

      <div className="settings-savebar">
        <div><strong>语音设置</strong></div>
        <Button variant="primary" onClick={() => void save()} loading={saving}>保存语音设置</Button>
      </div>
    </div>
  );
}

// ---------------------------------------------------------------------------
// Appearance
// ---------------------------------------------------------------------------

function AppearancePanel() {
  const { theme, changeTheme } = useAppStore();
  const options: Array<{ value: "light" | "dark"; label: string; hint: string }> = [
    { value: "light", label: "浅色", hint: "浅灰背景，适合常规环境" },
    { value: "dark", label: "深色", hint: "低亮度背景，适合弱光环境" },
  ];

  return (
    <div className="settings-panel">
      <div className="settings-card">
        <div className="card-heading">
          <h3>主题</h3>
        </div>
        <div className="theme-options" role="group" aria-label="主题选择">
          {options.map((option) => {
            const active = theme === option.value;
            return (
              <button
                key={option.value}
                type="button"
                className={cx("theme-choice", active && "is-active")}
                aria-pressed={active}
                onClick={() => changeTheme(option.value)}
              >
                <span className="theme-choice__label">
                  <strong>{option.label}</strong>
                  <small>{option.hint}</small>
                </span>
                {active && <Check size={15} aria-hidden="true" />}
              </button>
            );
          })}
        </div>
        <p className="field-hint">切换立即生效。</p>
      </div>
    </div>
  );
}

// ---------------------------------------------------------------------------
// About
// ---------------------------------------------------------------------------

function AboutPanel() {
  const { snapshot, toast, refreshDashboard } = useAppStore();
  const health = snapshot?.health;
  const copyPath = async (value: string, label: string) => {
    const ok = await copyText(value);
    if (ok) toast("success", `已复制${label}`);
    else toast("error", "复制失败，请手动选择路径文本。");
  };

  return (
    <div className="settings-panel">
      <div className="about-summary">
        <BrandMark size={34} />
        <div>
          <h3>呦呦 YOUYOU</h3>
          <p>本地优先的个人 AI Agent 工作中枢</p>
        </div>
      </div>

      <div className="about-grid">
        <div className="settings-card">
          <div className="card-heading">
            <h3>应用信息</h3>
          </div>
          <dl className="about-facts">
            <div><dt>版本</dt><dd>{health?.version ?? "—"}</dd></div>
            <div><dt>运行状态</dt><dd><span className="inline-status"><span className="status-dot" aria-hidden="true" />{health?.status === "running" ? "本地服务运行中" : health?.status ?? "—"}</span></dd></div>
            <div><dt>运行方式</dt><dd>本地优先</dd></div>
            <div><dt>技术栈</dt><dd>Wails 3 · React · TypeScript · Vite · Go · SQLite</dd></div>
          </dl>
        </div>
        <div className="settings-card">
          <div className="card-heading">
            <h3>数据位置</h3>
            <button type="button" className="icon-btn icon-btn--small" aria-label="刷新健康状态" title="刷新" onClick={() => void refreshDashboard(true)}>
              <RefreshCw size={14} aria-hidden="true" />
            </button>
          </div>
          <div className="path-block">
            <span className="path-block__label"><Database size={14} aria-hidden="true" /> 数据库路径</span>
            <div className="path-block__row">
              <code>{health?.database_path || "—"}</code>
              {health?.database_path && (
                <button type="button" className="icon-btn icon-btn--small" aria-label="复制数据库路径" onClick={() => void copyPath(health.database_path, "数据库路径")}>
                  <Copy size={14} aria-hidden="true" />
                </button>
              )}
            </div>
          </div>
          <div className="path-block">
            <span className="path-block__label"><Folder size={14} aria-hidden="true" /> 数据目录</span>
            <div className="path-block__row">
              <code>{health?.data_directory || "—"}</code>
              {health?.data_directory && (
                <button type="button" className="icon-btn icon-btn--small" aria-label="复制数据目录" onClick={() => void copyPath(health.data_directory, "数据目录")}>
                  <Copy size={14} aria-hidden="true" />
                </button>
              )}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
