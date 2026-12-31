import { AlertTriangle, CheckCircle2, Info, X } from "lucide-react";
import { useAppStore } from "../store/AppStore";
import { cx } from "../lib/format";

export function ToastViewport() {
  const { toasts, dismissToast } = useAppStore();
  return (
    <div className="toast-viewport" aria-live="polite" aria-relevant="additions">
      {toasts.map((item) => {
        const Icon = item.kind === "success" ? CheckCircle2 : item.kind === "error" ? AlertTriangle : Info;
        return (
          <div
            key={item.id}
            className={cx("toast", `toast--${item.kind}`)}
            role={item.kind === "error" ? "alert" : "status"}
          >
            <Icon size={18} className="toast__icon" aria-hidden="true" />
            <div className="toast__body">
              <p className="toast__title">{item.title ?? item.message}</p>
              {item.title && <p className="toast__message">{item.message}</p>}
            </div>
            <button
              type="button"
              className="toast__close"
              aria-label="关闭提示"
              onClick={() => dismissToast(item.id)}
            >
              <X size={15} aria-hidden="true" />
            </button>
          </div>
        );
      })}
    </div>
  );
}
