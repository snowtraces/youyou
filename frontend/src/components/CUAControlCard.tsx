import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import { errorMessage } from "../lib/format";
import { useAppStore } from "../store/AppStore";
import { Badge, Button, InlineNotice } from "./ui";

export function CUAControlCard() {
  const { toast } = useAppStore();
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [enabled, setEnabled] = useState(false);
  const [estopActive, setEstopActive] = useState(false);
  const [estopReason, setEstopReason] = useState("");
  const [mode, setMode] = useState<string>("conversation");
  const [grants, setGrants] = useState<Array<{ scope: string; task_id: string; process_name: string; window_title?: string }>>([]);
  const [browserGrants, setBrowserGrants] = useState<Array<{ scope: string; task_id: string; endpoint?: string; url?: string }>>([]);

  const refresh = useCallback(async () => {
    try {
      const status = await api.GetCUAStatus();
      setEnabled(Boolean(status.enabled));
      setMode(status.mode ?? "conversation");
      setEstopActive(Boolean(status.emergency_stop?.active));
      setEstopReason(status.emergency_stop?.reason ?? "");
      setGrants(Array.isArray(status.grants) ? status.grants : []);
      setBrowserGrants(Array.isArray(status.browser_grants) ? status.browser_grants : []);
    } catch {
      // Non-fatal in settings view
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void refresh();
    const off = api.subscribe((event) => {
      if (event.type.startsWith("cua.")) {
        void refresh();
      }
    });
    return off;
  }, [refresh]);

  const toggleEstop = async () => {
    setBusy(true);
    try {
      const next = !estopActive;
      await api.SetCUAEmergencyStop(next, next ? "用户在安全设置中触发急停" : "");
      toast(next ? "error" : "success", next ? "已激活 Computer Use 全局急停。" : "已解除 Computer Use 全局急停。");
      await refresh();
    } catch (caught) {
      toast("error", errorMessage(caught));
    } finally {
      setBusy(false);
    }
  };

  const revoke = async (scopeID: string, scope: string) => {
    setBusy(true);
    try {
      await api.RevokeCUAGrant(scopeID, scope);
      toast("success", "已撤销该对话的 CUA 授权。");
      await refresh();
    } catch (caught) {
      toast("error", errorMessage(caught));
    } finally {
      setBusy(false);
    }
  };

  const totalGrants = grants.length + browserGrants.length;

  return (
    <div className="panel" style={{ marginTop: 16 }}>
      <div className="panel__head">
        <div>
          <h3>桌面操控（Computer Use）安全控制</h3>
          <p className="muted">
            纯 Go Win32 / UI Automation 后端；<code>computer.*</code> 工具默认关闭，可在「工具」页按需启用。
          </p>
        </div>
        <div style={{ display: "flex", gap: 8, alignItems: "center" }}>
          <Badge tone={mode === "full" ? "warning" : "neutral"}>{mode === "full" ? "完全权限" : "对话级审批"}</Badge>
          <Badge tone={enabled ? "info" : "neutral"}>{enabled ? "工具已启用" : "默认已关闭"}</Badge>
          <Button
            variant={estopActive ? "primary" : "danger"}
            loading={busy || loading}
            onClick={() => void toggleEstop()}
          >
            {estopActive ? "解除急停" : "一键急停"}
          </Button>
        </div>
      </div>

      {estopActive && (
        <InlineNotice tone="danger" title="全局急停已激活">
          {estopReason || "所有 Computer Use 写操作已被阻止，仅允许只读窗口枚举。"}
        </InlineNotice>
      )}

      <div style={{ marginTop: 12 }}>
        <strong style={{ fontSize: 13 }}>当前对话级授权（{totalGrants}）</strong>
        {totalGrants === 0 ? (
          <p className="muted" style={{ marginTop: 6 }}>
            暂无活跃授权。在「对话级审批」模式下，桌面应用、浏览器站点及 browser.evaluate 授权在当前对话内持久生效，删除对话或手动撤销时失效。
          </p>
        ) : (
          <div style={{ display: "grid", gap: 8, marginTop: 8 }}>
            {grants.map((grant) => (
              <div
                key={`desktop:${grant.task_id}:${grant.scope}`}
                style={{
                  display: "flex",
                  justifyContent: "space-between",
                  alignItems: "center",
                  padding: "8px 12px",
                  borderRadius: 8,
                  border: "1px solid var(--border)",
                }}
              >
                <div>
                  <Badge tone="neutral">桌面</Badge>{" "}
                  <code>{grant.process_name}</code>
                  {grant.window_title && <span className="muted"> · {grant.window_title}</span>}
                  <div className="muted" style={{ fontSize: 12 }}>对话 / 作用域 ID：{grant.task_id}</div>
                </div>
                <Button variant="secondary" disabled={busy} onClick={() => void revoke(grant.task_id, grant.scope)}>
                  撤销授权
                </Button>
              </div>
            ))}
            {browserGrants.map((grant) => (
              <div
                key={`browser:${grant.task_id}:${grant.scope}`}
                style={{
                  display: "flex",
                  justifyContent: "space-between",
                  alignItems: "center",
                  padding: "8px 12px",
                  borderRadius: 8,
                  border: "1px solid var(--border)",
                }}
              >
                <div>
                  <Badge tone="info">浏览器/Node</Badge>{" "}
                  <code>{grant.url || grant.endpoint || grant.scope}</code>
                  <div className="muted" style={{ fontSize: 12 }}>对话 / 作用域 ID：{grant.task_id}</div>
                </div>
                <Button variant="secondary" disabled={busy} onClick={() => void revoke(grant.task_id, grant.scope)}>
                  撤销授权
                </Button>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
