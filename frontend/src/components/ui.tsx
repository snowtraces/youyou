import {
  useEffect,
  useId,
  useRef,
  type ButtonHTMLAttributes,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import {
  AlertTriangle,
  Check,
  ChevronDown,
  LoaderCircle,
  ShieldAlert,
  X,
  type LucideIcon,
} from "lucide-react";
import { RISK_LABELS } from "../api/types";
import { cx, type Tone } from "../lib/format";

type ButtonVariant = "primary" | "secondary" | "ghost" | "danger" | "soft";
type ButtonSize = "sm" | "md";

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: ButtonSize;
  loading?: boolean;
  icon?: ReactNode;
}

export function Button({
  variant = "secondary",
  size = "md",
  loading = false,
  icon,
  className,
  children,
  disabled,
  type = "button",
  ...rest
}: ButtonProps) {
  return (
    <button
      type={type}
      className={cx("btn", `btn--${variant}`, `btn--${size}`, className)}
      disabled={disabled || loading}
      aria-busy={loading || undefined}
      {...rest}
    >
      {loading ? <LoaderCircle className="icon spin" aria-hidden="true" /> : icon}
      {children != null && <span>{children}</span>}
    </button>
  );
}

export function Badge({
  tone = "neutral",
  icon: Icon,
  spin,
  children,
  className,
}: {
  tone?: Tone;
  icon?: LucideIcon;
  spin?: boolean;
  children: ReactNode;
  className?: string;
}) {
  const shouldSpin = spin ?? Icon === LoaderCircle;
  return (
    <span className={cx("badge", `badge--${tone}`, className)}>
      {Icon && <Icon size={12} className={cx("icon", shouldSpin && "spin")} aria-hidden="true" />}
      {children}
    </span>
  );
}

export function RiskBadge({ level, compact = false }: { level: number; compact?: boolean }) {
  const value = Math.max(0, Math.min(4, Number(level) || 0));
  const label = RISK_LABELS[value] ?? `L${value}`;
  return (
    <span className={cx("risk-badge", `risk-badge--${value}`)} title={label}>
      {compact ? `L${value}` : label}
    </span>
  );
}

export function Switch({
  checked,
  onChange,
  disabled,
  label,
  describedBy,
}: {
  checked: boolean;
  onChange: (next: boolean) => void;
  disabled?: boolean;
  label: string;
  describedBy?: string;
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      aria-describedby={describedBy}
      disabled={disabled}
      className={cx("switch", checked && "is-on")}
      onClick={() => onChange(!checked)}
    >
      <span className="switch__thumb" aria-hidden="true" />
    </button>
  );
}

export function Spinner({ size = 16, label }: { size?: number; label?: string }) {
  return (
    <span className="spinner-wrap" role={label ? "status" : undefined} aria-label={label}>
      <LoaderCircle size={size} className="icon spin" aria-hidden="true" />
      {label && <span className="sr-only">{label}</span>}
    </span>
  );
}

export function EmptyState({
  icon: Icon,
  title,
  description,
  action,
  compact = false,
}: {
  icon: LucideIcon;
  title: string;
  description?: string;
  action?: ReactNode;
  compact?: boolean;
}) {
  return (
    <div className={cx("empty-state", compact && "empty-state--compact")}>
      <Icon size={compact ? 16 : 18} strokeWidth={1.7} className="empty-state__icon" aria-hidden="true" />
      <h3>{title}</h3>
      {description && <p>{description}</p>}
      {action && <div className="empty-state__action">{action}</div>}
    </div>
  );
}

export function Skeleton({ className }: { className?: string }) {
  return <span className={cx("skeleton", className)} aria-hidden="true" />;
}

export function SkeletonRows({ count = 3 }: { count?: number }) {
  return (
    <div className="skeleton-rows" role="status" aria-label="正在加载">
      {Array.from({ length: count }).map((_, index) => (
        <div className="skeleton-row" key={index}>
          <Skeleton className="skeleton--avatar" />
          <div className="skeleton-row__lines">
            <Skeleton className="skeleton--title" />
            <Skeleton className="skeleton--line" />
          </div>
        </div>
      ))}
      <span className="sr-only">正在加载内容…</span>
    </div>
  );
}

export interface ModalProps {
  open: boolean;
  onClose: () => void;
  title: string;
  description?: string;
  children: ReactNode;
  footer?: ReactNode;
  size?: "sm" | "md" | "lg";
  busy?: boolean;
  icon?: LucideIcon;
  className?: string;
}

const FOCUSABLE =
  'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

export function Modal({
  open,
  onClose,
  title,
  description,
  children,
  footer,
  size = "md",
  busy = false,
  icon: Icon,
  className,
}: ModalProps) {
  const titleId = useId();
  const descriptionId = useId();
  const panelRef = useRef<HTMLDivElement>(null);
  const onCloseRef = useRef(onClose);
  const busyRef = useRef(busy);
  onCloseRef.current = onClose;
  busyRef.current = busy;

  useEffect(() => {
    if (!open) return;
    const previous = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const panel = panelRef.current;
    if (!panel) return;
    const focusTimer = window.setTimeout(() => {
      const preferred = panel.querySelector<HTMLElement>("[data-autofocus]");
      const first = panel.querySelector<HTMLElement>(FOCUSABLE);
      (preferred ?? first ?? panel).focus();
    }, 30);

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        if (!busyRef.current) onCloseRef.current();
        return;
      }
      if (event.key !== "Tab") return;
      const focusable = Array.from(panel.querySelectorAll<HTMLElement>(FOCUSABLE)).filter(
        (element) => element.offsetParent !== null || element === document.activeElement,
      );
      if (focusable.length === 0) {
        event.preventDefault();
        panel.focus();
        return;
      }
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      const active = document.activeElement;
      if (event.shiftKey && (active === first || !panel.contains(active))) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && (active === last || !panel.contains(active))) {
        event.preventDefault();
        first.focus();
      }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => {
      window.clearTimeout(focusTimer);
      document.removeEventListener("keydown", onKeyDown);
      document.body.style.overflow = previousOverflow;
      if (previous?.isConnected) previous.focus();
    };
  }, [open]);

  if (!open) return null;

  return createPortal(
    <div
      className="modal-backdrop"
      onMouseDown={(event) => {
        if (event.target === event.currentTarget && !busy) onClose();
      }}
    >
      <div
        ref={panelRef}
        className={cx("modal", `modal--${size}`, className)}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        aria-describedby={description ? descriptionId : undefined}
        tabIndex={-1}
      >
        <header className="modal__header">
          <div className="modal__heading">
            {Icon && (
              <span className="modal__icon" aria-hidden="true">
                <Icon size={19} />
              </span>
            )}
            <div>
              <h2 id={titleId}>{title}</h2>
              {description && (
                <p id={descriptionId} className="modal__description">
                  {description}
                </p>
              )}
            </div>
          </div>
          <button
            type="button"
            className="icon-btn"
            aria-label="关闭弹窗"
            onClick={() => !busy && onClose()}
            disabled={busy}
          >
            <X size={18} aria-hidden="true" />
          </button>
        </header>
        <div className="modal__body">{children}</div>
        {footer && <footer className="modal__footer">{footer}</footer>}
      </div>
    </div>,
    document.body,
  );
}

export function ConfirmDialog({
  open,
  onClose,
  onConfirm,
  title,
  description,
  children,
  confirmLabel = "确认",
  cancelLabel = "取消",
  tone = "danger",
  busy = false,
}: {
  open: boolean;
  onClose: () => void;
  onConfirm: () => void;
  title: string;
  description?: string;
  children?: ReactNode;
  confirmLabel?: string;
  cancelLabel?: string;
  tone?: "danger" | "primary";
  busy?: boolean;
}) {
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={title}
      description={description}
      size="sm"
      busy={busy}
      icon={tone === "danger" ? AlertTriangle : undefined}
      footer={
        <>
          <Button onClick={onClose} disabled={busy}>
            {cancelLabel}
          </Button>
          <Button variant={tone === "danger" ? "danger" : "primary"} onClick={onConfirm} loading={busy}>
            {confirmLabel}
          </Button>
        </>
      }
    >
      {children}
    </Modal>
  );
}

/** Accessible disclosure used for tool input/output and schema previews. */
export function Disclosure({
  summary,
  meta,
  children,
  defaultOpen = false,
  className,
}: {
  summary: ReactNode;
  meta?: ReactNode;
  children: ReactNode;
  defaultOpen?: boolean;
  className?: string;
}) {
  return (
    <details className={cx("disclosure", className)} open={defaultOpen || undefined}>
      <summary>
        <ChevronDown size={14} className="disclosure__chevron" aria-hidden="true" />
        <span className="disclosure__summary">{summary}</span>
        {meta && <span className="disclosure__meta">{meta}</span>}
      </summary>
      <div className="disclosure__content">{children}</div>
    </details>
  );
}

export function InlineNotice({
  tone = "info",
  title,
  children,
  action,
}: {
  tone?: "info" | "warning" | "danger" | "success";
  title?: string;
  children?: ReactNode;
  action?: ReactNode;
}) {
  const Icon = tone === "warning" || tone === "danger" ? AlertTriangle : tone === "success" ? Check : ShieldAlert;
  return (
    <div className={cx("notice", `notice--${tone}`)} role={tone === "danger" ? "alert" : "note"}>
      <Icon size={17} className="notice__icon" aria-hidden="true" />
      <div className="notice__body">
        {title && <strong>{title}</strong>}
        {children && <div>{children}</div>}
      </div>
      {action && <div className="notice__action">{action}</div>}
    </div>
  );
}
