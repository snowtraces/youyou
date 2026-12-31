import { useState } from "react";
import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ShieldAlert,
  XCircle,
} from "lucide-react";
import type { Approval } from "../api/types";
import { APPROVAL_STATUS_LABELS } from "../api/types";
import { cx, errorMessage, formatFullTime, prettyJson } from "../lib/format";
import { useAppStore } from "../store/AppStore";
import { Button, InlineNotice, Modal, RiskBadge } from "./ui";

const APPROVE_REASONS = ["已核对命令，允许继续执行", "影响范围符合预期，可以执行", "仅操作授权工作区内的文件"];
const REJECT_REASONS = ["命令或参数需要调整", "影响范围过大，暂不执行", "目标路径不正确", "现在不需要执行"];

export function ApprovalCard({ approval, compact = false }: { approval: Approval; compact?: boolean }) {
  const { api, refreshDashboard, refreshTaskDetail, toast } = useAppStore();
  const [decision, setDecision] = useState<"approve" | "reject" | null>(null);
  const [selectedReason, setSelectedReason] = useState("");
  const [customReason, setCustomReason] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [showInput, setShowInput] = useState(false);
  const pending = approval.status === "pending";

  const openDecision = (kind: "approve" | "reject") => {
    setDecision(kind);
    setSelectedReason("");
    setCustomReason("");
    setError(null);
  };

  const closeDecision = () => {
    if (busy) return;
    setDecision(null);
    setError(null);
  };

  const reason = customReason.trim() || selectedReason;
  const presets = decision === "approve" ? APPROVE_REASONS : REJECT_REASONS;

  const submit = async () => {
    if (!decision) return;
    if (!reason) {
      setError("请选择或填写一条原因，再提交决定。");
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const result = await api.DecideApproval({
        approval_id: approval.id,
        approved: decision === "approve",
        reason,
      });
      if (!result) throw new Error("审批结果为空，请刷新后确认状态。");
      toast(
        "success",
        decision === "approve"
          ? `已批准 ${approval.tool_name}，任务将继续执行。`
          : `已拒绝 ${approval.tool_name}，任务将停止。`,
      );
      setDecision(null);
      await Promise.all([refreshDashboard(true), refreshTaskDetail(approval.task_id, true)]);
    } catch (caught) {
      const message = errorMessage(caught);
      setError(message);
      toast("error", message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <article className={cx("approval-card", pending ? "is-pending" : "is-resolved", compact && "approval-card--compact")}>
      <div className="approval-card__head">
        <div className="approval-card__title">
          {pending ? (
            <AlertTriangle size={17} aria-hidden="true" />
          ) : approval.status === "approved" ? (
            <CheckCircle2 size={17} aria-hidden="true" />
          ) : (
            <XCircle size={17} aria-hidden="true" />
          )}
          <code>{approval.tool_name}</code>
          <RiskBadge level={approval.risk_level} compact={compact} />
        </div>
        <span className={`approval-state approval-state--${approval.status}`}>
          {APPROVAL_STATUS_LABELS[approval.status] ?? approval.status}
        </span>
      </div>

      {approval.summary && <p className="approval-card__summary">{approval.summary}</p>}
      <p className="approval-card__reason">
        <span>审批原因</span>
        {approval.reason}
      </p>

      {!pending && approval.decision_reason && (
        <p className="approval-card__decision">
          <strong>处理说明：</strong>
          {approval.decision_reason}
          {approval.decided_at ? ` · ${formatFullTime(approval.decided_at)}` : ""}
        </p>
      )}

      <div className="approval-card__input">
        <button
          type="button"
          className="text-disclosure"
          onClick={() => setShowInput((value) => !value)}
          aria-expanded={showInput}
        >
          <ChevronDown size={14} className={showInput ? "is-open" : ""} aria-hidden="true" />
          待审批输入
        </button>
        {showInput && <pre className="json-view">{prettyJson(approval.input)}</pre>}
      </div>

      {pending && (
        <div className="approval-card__actions">
          <Button variant="soft" size="sm" icon={<XCircle size={15} />} onClick={() => openDecision("reject")}>
            拒绝
          </Button>
          <Button variant="primary" size="sm" icon={<CheckCircle2 size={15} />} onClick={() => openDecision("approve")}>
            批准并继续
          </Button>
        </div>
      )}

      <Modal
        open={decision !== null}
        onClose={closeDecision}
        title={decision === "approve" ? "批准这项操作" : "拒绝这项操作"}
        description="请选择或填写原因。"
        size="md"
        busy={busy}
        icon={decision === "approve" ? CheckCircle2 : ShieldAlert}
        footer={
          <>
            <Button onClick={closeDecision} disabled={busy}>
              暂不处理
            </Button>
            <Button
              variant={decision === "approve" ? "primary" : "danger"}
              onClick={submit}
              loading={busy}
              disabled={!reason}
            >
              {decision === "approve" ? "确认批准并继续" : "确认拒绝并停止"}
            </Button>
          </>
        }
      >
        <div className="approval-dialog__summary">
          <div className="approval-dialog__row">
            <span>工具</span>
            <code>{approval.tool_name}</code>
          </div>
          <div className="approval-dialog__row">
            <span>风险级别</span>
            <RiskBadge level={approval.risk_level} />
          </div>
          <div className="approval-dialog__row">
            <span>请求时间</span>
            <span>{formatFullTime(approval.requested_at)}</span>
          </div>
          <p>{approval.reason}</p>
          {approval.summary && <p className="approval-dialog__impact">{approval.summary}</p>}
        </div>

        <details className="disclosure disclosure--dialog">
          <summary>
            <ChevronDown size={14} className="disclosure__chevron" aria-hidden="true" />
            <span className="disclosure__summary">查看待审批输入</span>
          </summary>
          <div className="disclosure__content">
            <pre className="json-view">{prettyJson(approval.input)}</pre>
          </div>
        </details>

        {error && (
          <InlineNotice tone="danger">
            <span>{error}</span>
          </InlineNotice>
        )}

        <fieldset className="reason-fieldset">
          <legend>选择原因</legend>
          <div className="reason-options">
            {presets.map((item) => (
              <button
                key={item}
                type="button"
                className={`reason-option ${selectedReason === item && !customReason ? "is-selected" : ""}`}
                aria-pressed={selectedReason === item && !customReason}
                onClick={() => {
                  setSelectedReason(item);
                  setCustomReason("");
                  setError(null);
                }}
              >
                {item}
              </button>
            ))}
          </div>
        </fieldset>

        <div className="field">
          <label htmlFor={`approval-reason-${approval.id}`}>其他原因（选填）</label>
          <textarea
            id={`approval-reason-${approval.id}`}
            data-autofocus
            rows={3}
            value={customReason}
            onChange={(event) => {
              setCustomReason(event.target.value);
              setSelectedReason("");
              setError(null);
            }}
            placeholder={decision === "approve" ? "例如：已核对路径，只会影响 release/old。" : "例如：先保留旧目录，等发布后再清理。"}
            aria-invalid={Boolean(error) || undefined}
          />
        </div>
        {!reason && <p className="field-hint">请选择或填写原因。</p>}
      </Modal>
    </article>
  );
}
