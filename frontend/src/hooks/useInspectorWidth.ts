import { useCallback, useEffect, useRef, useState } from "react";
import type { KeyboardEvent as ReactKeyboardEvent, PointerEvent as ReactPointerEvent } from "react";

export const INSPECTOR_WIDTH_KEY = "youyou-inspector-width";
export const DEFAULT_INSPECTOR_WIDTH = 320;
export const MIN_INSPECTOR_WIDTH = 260;
export const MAX_INSPECTOR_WIDTH = 640;
const KEYBOARD_STEP = 16;

function getViewportMaxWidth(viewportWidth: number): number {
  if (viewportWidth < 1400) {
    const ratio = viewportWidth <= 760 ? 0.94 : 0.92;
    return Math.max(MIN_INSPECTOR_WIDTH, Math.floor(viewportWidth * ratio));
  }
  return Math.max(MIN_INSPECTOR_WIDTH, Math.min(MAX_INSPECTOR_WIDTH, viewportWidth - 420));
}

function clampWidth(width: number, viewportWidth = typeof window === "undefined" ? 1600 : window.innerWidth): number {
  const maxWidth = getViewportMaxWidth(viewportWidth);
  return Math.round(Math.min(maxWidth, Math.max(MIN_INSPECTOR_WIDTH, width)));
}

function readStoredWidth(): number {
  try {
    const raw = window.localStorage.getItem(INSPECTOR_WIDTH_KEY);
    if (!raw) return DEFAULT_INSPECTOR_WIDTH;
    const parsed = Number(raw);
    if (!Number.isFinite(parsed)) return DEFAULT_INSPECTOR_WIDTH;
    return clampWidth(parsed);
  } catch {
    return DEFAULT_INSPECTOR_WIDTH;
  }
}

function persistWidth(width: number): void {
  try {
    window.localStorage.setItem(INSPECTOR_WIDTH_KEY, String(Math.round(width)));
  } catch {
    // 忽略隐私模式或配额限制导致的写入失败
  }
}

export function useInspectorWidth() {
  const [width, setWidth] = useState<number>(() =>
    typeof window === "undefined" ? DEFAULT_INSPECTOR_WIDTH : readStoredWidth(),
  );
  const [isResizing, setIsResizing] = useState(false);

  const widthRef = useRef(width);
  widthRef.current = width;

  const dragStateRef = useRef<{ startX: number; startWidth: number } | null>(null);

  // 视口尺寸变化时仅约束当前展示宽度，避免遮挡主区域
  useEffect(() => {
    const handleResize = () => {
      setWidth((prev) => clampWidth(prev, window.innerWidth));
    };
    window.addEventListener("resize", handleResize);
    return () => window.removeEventListener("resize", handleResize);
  }, []);

  // 拖动期间锁定光标并禁止选中文本
  useEffect(() => {
    if (!isResizing) return;
    document.body.classList.add("inspector-resizing");

    const handlePointerMove = (event: PointerEvent) => {
      const state = dragStateRef.current;
      if (!state) return;
      const next = clampWidth(state.startWidth + (state.startX - event.clientX), window.innerWidth);
      widthRef.current = next;
      setWidth(next);
    };

    const handlePointerUp = () => {
      if (!dragStateRef.current) return;
      dragStateRef.current = null;
      setIsResizing(false);
      persistWidth(widthRef.current);
    };

    window.addEventListener("pointermove", handlePointerMove);
    window.addEventListener("pointerup", handlePointerUp);
    window.addEventListener("pointercancel", handlePointerUp);

    return () => {
      document.body.classList.remove("inspector-resizing");
      window.removeEventListener("pointermove", handlePointerMove);
      window.removeEventListener("pointerup", handlePointerUp);
      window.removeEventListener("pointercancel", handlePointerUp);
    };
  }, [isResizing]);

  const onResizeStart = useCallback((event: ReactPointerEvent<HTMLDivElement>) => {
    if (event.button !== 0 && event.pointerType === "mouse") return;
    event.preventDefault();
    dragStateRef.current = {
      startX: event.clientX,
      startWidth: widthRef.current,
    };
    setIsResizing(true);
  }, []);

  const onResizeDoubleClick = useCallback(() => {
    const next = clampWidth(DEFAULT_INSPECTOR_WIDTH, window.innerWidth);
    widthRef.current = next;
    setWidth(next);
    persistWidth(next);
  }, []);

  const onResizeKeyDown = useCallback((event: ReactKeyboardEvent<HTMLDivElement>) => {
    let next: number | null = null;
    if (event.key === "ArrowLeft") {
      next = clampWidth(widthRef.current + KEYBOARD_STEP, window.innerWidth);
    } else if (event.key === "ArrowRight") {
      next = clampWidth(widthRef.current - KEYBOARD_STEP, window.innerWidth);
    } else if (event.key === "Home") {
      next = MIN_INSPECTOR_WIDTH;
    } else if (event.key === "End") {
      next = getViewportMaxWidth(window.innerWidth);
    }
    if (next === null) return;
    event.preventDefault();
    widthRef.current = next;
    setWidth(next);
    persistWidth(next);
  }, []);

  const maxWidth = typeof window === "undefined" ? MAX_INSPECTOR_WIDTH : getViewportMaxWidth(window.innerWidth);

  return {
    inspectorWidth: width,
    minInspectorWidth: MIN_INSPECTOR_WIDTH,
    maxInspectorWidth: maxWidth,
    isResizing,
    onResizeStart,
    onResizeDoubleClick,
    onResizeKeyDown,
  };
}
