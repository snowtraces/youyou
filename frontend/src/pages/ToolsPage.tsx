import { useState } from "react";
import { RefreshCw, Wrench } from "lucide-react";
import type { ToolDefinition } from "../api/types";
import { Button, Disclosure, EmptyState, RiskBadge, Switch } from "../components/ui";
import { cx, errorMessage, formatDuration, prettyJson } from "../lib/format";
import { useAppStore } from "../store/AppStore";

export function ToolsPage() {
  const { api, snapshot, refreshDashboard, toast } = useAppStore();
  const tools = snapshot?.tools ?? [];
  const [pendingName, setPendingName] = useState<string | null>(null);
  const enabledCount = tools.filter((tool) => tool.enabled).length;

  const toggleTool = async (tool: ToolDefinition, enabled: boolean) => {
    if (pendingName) return;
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

  return (
    <div className="tools-page">
      <div className="list-toolbar list-toolbar--page">
        <span className="muted-note">共 {tools.length} 个 · 已启用 {enabledCount} 个</span>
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
        <div className="tool-grid" aria-busy={pendingName !== null}>
          {tools.map((tool) => {
            const risk = Number(tool.risk_level) || 0;
            const switching = pendingName === tool.name;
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
                    disabled={pendingName !== null}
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
      )}
    </div>
  );
}
