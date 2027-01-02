import { useMemo, useState } from "react";
import { RefreshCw, Wrench } from "lucide-react";
import type { ToolDefinition } from "../api/types";
import { Badge, Button, Disclosure, EmptyState, RiskBadge, Switch } from "../components/ui";
import { cx, errorMessage, formatDuration, prettyJson } from "../lib/format";
import { useAppStore } from "../store/AppStore";

interface ToolGroupDef {
  id: string;
  label: string;
  description: string;
  order: number;
}

const TOOL_GROUPS: Record<string, ToolGroupDef> = {
  computer: {
    id: "computer",
    label: "桌面操控（Computer Use）",
    description: "Windows UI Automation 控件操作、窗口枚举、截图与键鼠输入。",
    order: 1,
  },
  filesystem: {
    id: "filesystem",
    label: "文件系统",
    description: "工作区及授权目录内的读写、列表与检索。",
    order: 2,
  },
  shell: {
    id: "shell",
    label: "终端与命令",
    description: "PowerShell / Shell 本地命令执行。",
    order: 3,
  },
  web: {
    id: "web",
    label: "网页搜索与抓取",
    description: "多引擎网页检索与正文读取。",
    order: 4,
  },
  external: {
    id: "external",
    label: "外部 Agent",
    description: "Codex / DeepSeek Harness CLI 子进程委派。",
    order: 5,
  },
  records: {
    id: "records",
    label: "记忆与任务",
    description: "长期记忆检索、分层下钻与任务查询。",
    order: 6,
  },
  schedule: {
    id: "schedule",
    label: "定时调度",
    description: "单次、每日、每周与间隔定时任务管理。",
    order: 7,
  },
  other: {
    id: "other",
    label: "其他 / MCP 工具",
    description: "通过 MCP 或扩展注册的工具。",
    order: 99,
  },
};

function groupKeyForTool(name: string): string {
  const prefix = name.split(".")[0]?.toLowerCase() ?? "";
  if (prefix === "computer") return "computer";
  if (prefix === "filesystem") return "filesystem";
  if (prefix === "shell" || prefix === "powershell") return "shell";
  if (prefix === "web") return "web";
  if (prefix === "codex" || prefix === "dsh") return "external";
  if (prefix === "memory" || prefix === "task") return "records";
  if (prefix === "schedule") return "schedule";
  return "other";
}

export function ToolsPage() {
  const { api, snapshot, refreshDashboard, toast } = useAppStore();
  const tools = snapshot?.tools ?? [];
  const [pendingName, setPendingName] = useState<string | null>(null);
  const [pendingGroup, setPendingGroup] = useState<{ id: string; enabled: boolean } | null>(null);
  const enabledCount = tools.filter((tool) => tool.enabled).length;
  const busy = pendingName !== null || pendingGroup !== null;

  const groups = useMemo(() => {
    const bucket = new Map<string, ToolDefinition[]>();
    for (const tool of tools) {
      const key = groupKeyForTool(tool.name);
      const list = bucket.get(key) ?? [];
      list.push(tool);
      bucket.set(key, list);
    }
    return [...bucket.entries()]
      .map(([key, items]) => ({
        meta: TOOL_GROUPS[key] ?? TOOL_GROUPS.other,
        items: [...items].sort((a, b) => a.name.localeCompare(b.name)),
      }))
      .sort((a, b) => a.meta.order - b.meta.order);
  }, [tools]);

  const toggleTool = async (tool: ToolDefinition, enabled: boolean) => {
    if (busy) return;
    setPendingName(tool.name);
    try {
      await api.SetToolEnabled(tool.name, enabled);
      await refreshDashboard(true);
      toast("success", enabled ? `已启用 ${tool.name}` : `已停用 ${tool.name}`);
    } catch (error) {
      toast("error", errorMessage(error));
    } finally {
      setPendingName(null);
    }
  };

  const toggleGroup = async (group: { meta: ToolGroupDef; items: ToolDefinition[] }, enabled: boolean) => {
    if (busy) return;
    const targets = group.items.filter((tool) => tool.enabled !== enabled);
    if (targets.length === 0) return;
    setPendingGroup({ id: group.meta.id, enabled });
    try {
      for (const tool of targets) {
        await api.SetToolEnabled(tool.name, enabled);
      }
      await refreshDashboard(true);
      toast(
        "success",
        enabled
          ? `已一键启用「${group.meta.label}」（${targets.length} 个工具）`
          : `已一键停用「${group.meta.label}」（${targets.length} 个工具）`,
      );
    } catch (error) {
      toast("error", errorMessage(error));
    } finally {
      setPendingGroup(null);
    }
  };

  return (
    <div className="tools-page">
      <div className="list-toolbar list-toolbar--page">
        <span className="muted-note">共 {groups.length} 组 · {tools.length} 个工具 · 已启用 {enabledCount} 个</span>
      </div>

      {tools.length === 0 ? (
        <div className="panel">
          <EmptyState
            icon={Wrench}
            title="暂无工具"
            action={<Button icon={<RefreshCw size={14} />} onClick={() => void refreshDashboard(true)}>刷新</Button>}
          />
        </div>
      ) : (
        <div style={{ display: "grid", gap: 16 }} aria-busy={busy}>
          {groups.map((group) => {
            const groupEnabled = group.items.filter((t) => t.enabled).length;
            const allEnabled = groupEnabled === group.items.length;
            const noneEnabled = groupEnabled === 0;
            const groupBusy = pendingGroup?.id === group.meta.id;
            return (
              <section key={group.meta.id} className="panel">
                <header className="panel__head" style={{ flexWrap: "wrap", gap: 10 }}>
                  <div>
                    <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
                      <h3 style={{ margin: 0 }}>{group.meta.label}</h3>
                      <Badge tone={allEnabled ? "success" : noneEnabled ? "neutral" : "info"}>
                        {groupEnabled} / {group.items.length}
                      </Badge>
                    </div>
                    <p className="muted" style={{ marginTop: 4 }}>{group.meta.description}</p>
                  </div>
                  <div style={{ display: "flex", gap: 8 }}>
                    <Button
                      variant="primary"
                      size="sm"
                      disabled={busy || allEnabled}
                      loading={groupBusy && pendingGroup?.enabled === true}
                      onClick={() => void toggleGroup(group, true)}
                    >
                      一键启用
                    </Button>
                    <Button
                      variant="secondary"
                      size="sm"
                      disabled={busy || noneEnabled}
                      loading={groupBusy && pendingGroup?.enabled === false}
                      onClick={() => void toggleGroup(group, false)}
                    >
                      一键停用
                    </Button>
                  </div>
                </header>

                <div className="tool-grid" style={{ marginTop: 12 }}>
                  {group.items.map((tool) => {
                    const risk = Number(tool.risk_level) || 0;
                    const switching = pendingName === tool.name || (groupBusy && pendingName === null);
                    return (
                      <article key={tool.name} className={cx("tool-card", !tool.enabled && "is-disabled", `tool-card--risk-${risk}`)}>
                        <header className="tool-card__head">
                          <div className="tool-card__identity">
                            <div>
                              <h3><code>{tool.name}</code></h3>
                              <span className="tool-card__state">
                                {switching ? (
                                  <><RefreshCw size={12} className="spin" aria-hidden="true" /> 正在更新…</>
                                ) : tool.enabled ? (
                                  <>已启用</>
                                ) : (
                                  <>已停用</>
                                )}
                              </span>
                            </div>
                          </div>
                          <Switch
                            checked={tool.enabled}
                            onChange={(next) => void toggleTool(tool, next)}
                            disabled={busy}
                            label={tool.enabled ? `停用工具 ${tool.name}` : `启用工具 ${tool.name}`}
                          />
                        </header>

                        <p className="tool-card__desc">{tool.description}</p>

                        <div className="tool-card__meta">
                          <RiskBadge level={risk} />
                          <span className="tool-meta">超时 {formatDuration(tool.timeout_seconds)}</span>
                        </div>

                        <div className="tool-card__schemas">
                          <Disclosure summary="输入 Schema">
                            <pre className="json-view">{tool.input_schema ? prettyJson(tool.input_schema) : "暂无输入 Schema"}</pre>
                          </Disclosure>
                          {tool.output_schema && (
                            <Disclosure summary="输出 Schema">
                              <pre className="json-view">{prettyJson(tool.output_schema)}</pre>
                            </Disclosure>
                          )}
                        </div>
                      </article>
                    );
                  })}
                </div>
              </section>
            );
          })}
        </div>
      )}
    </div>
  );
}
