import { useCallback, useEffect, useState } from "react";
import {
  AlertTriangle,
  Camera,
  ExternalLink,
  FolderOpen,
  Globe,
  Image as ImageIcon,
  Maximize2,
  Minimize2,
  RefreshCw,
} from "lucide-react";
import type { FilePreview } from "../api/types";
import { cx, errorMessage } from "../lib/format";
import { useAppStore } from "../store/AppStore";
import { Button, Modal } from "./ui";

const IMAGE_EXTENSIONS = new Set([".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg"]);
const HTML_EXTENSIONS = new Set([".html", ".htm"]);
const AUTO_HTML_PREVIEW_LIMIT = 2;

export function fileExt(path: string): string {
  const base = path.split(/[\\/]/).pop() ?? path;
  const idx = base.lastIndexOf(".");
  return idx >= 0 ? base.slice(idx).toLowerCase() : "";
}

export function fileBaseName(path: string): string {
  return path.split(/[\\/]/).pop() || path;
}

export function isImageArtifact(path: string): boolean {
  return IMAGE_EXTENSIONS.has(fileExt(path));
}

export function isHtmlArtifact(path: string): boolean {
  return HTML_EXTENSIONS.has(fileExt(path));
}

export function isPreviewableArtifact(path: string): boolean {
  return isImageArtifact(path) || isHtmlArtifact(path);
}

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

export interface PreviewLightboxTarget {
  title: string;
  preview: FilePreview;
  taskId?: string;
  path?: string;
}

export function PreviewLightboxModal({
  target,
  onClose,
}: {
  target: PreviewLightboxTarget | null;
  onClose: () => void;
}) {
  const { api, toast } = useAppStore();
  const [actualSize, setActualSize] = useState(false);
  const [opening, setOpening] = useState<"open" | "reveal" | null>(null);

  useEffect(() => {
    setActualSize(false);
  }, [target?.preview.data_url, target?.path]);

  if (!target) return null;
  const { preview, title, taskId, path } = target;
  const isVisual = (preview.kind === "image" || preview.kind === "html_screenshot") && Boolean(preview.data_url);
  const sizeLabel = formatBytes(preview.size_bytes);
  const dimensionLabel = preview.width && preview.height ? `${preview.width} × ${preview.height}` : "";

  const handleOpenPath = async (reveal: boolean) => {
    if (!taskId || !path) return;
    setOpening(reveal ? "reveal" : "open");
    try {
      await api.OpenTaskGeneratedFile(taskId, path, reveal);
    } catch (caught) {
      toast("error", errorMessage(caught));
    } finally {
      setOpening(null);
    }
  };

  return (
    <Modal
      open={Boolean(target)}
      onClose={onClose}
      title={title}
      description={[
        preview.kind === "html_screenshot" ? "HTML 截图预览" : preview.kind === "image" ? "图片预览" : "文本预览",
        dimensionLabel,
        sizeLabel,
        preview.cached ? "已缓存" : "",
      ]
        .filter(Boolean)
        .join(" · ")}
      size="lg"
      className="modal--preview"
      footer={
        <div className="preview-lightbox__footer">
          <div className="preview-lightbox__footer-left">
            {isVisual && (
              <Button
                size="sm"
                variant="ghost"
                icon={actualSize ? <Minimize2 size={14} /> : <Maximize2 size={14} />}
                onClick={() => setActualSize((prev) => !prev)}
              >
                {actualSize ? "适应窗口" : "原始大小"}
              </Button>
            )}
          </div>
          <div className="preview-lightbox__footer-right">
            {taskId && path && (
              <>
                <Button
                  size="sm"
                  variant="secondary"
                  icon={<ExternalLink size={14} />}
                  loading={opening === "open"}
                  disabled={opening !== null}
                  onClick={() => void handleOpenPath(false)}
                >
                  打开原文件
                </Button>
                <Button
                  size="sm"
                  variant="secondary"
                  icon={<FolderOpen size={14} />}
                  loading={opening === "reveal"}
                  disabled={opening !== null}
                  onClick={() => void handleOpenPath(true)}
                >
                  在文件夹中查看
                </Button>
              </>
            )}
            <Button size="sm" variant="primary" onClick={onClose}>
              关闭
            </Button>
          </div>
        </div>
      }
    >
      <div className={cx("preview-lightbox__body", actualSize && "is-actual-size")}>
        {preview.warning && (
          <div className="preview-lightbox__warning" role="status">
            <AlertTriangle size={14} aria-hidden="true" />
            <span>{preview.warning}</span>
          </div>
        )}
        {isVisual ? (
          <div className="preview-lightbox__stage">
            <img src={preview.data_url} alt={title} className="preview-lightbox__image" />
          </div>
        ) : (
          <pre className="preview-lightbox__text">
            {preview.content || "（无预览内容）"}
            {preview.truncated ? "\n\n… 内容已截断，请打开原文件查看完整内容。" : ""}
          </pre>
        )}
      </div>
    </Modal>
  );
}

type CardState =
  | { status: "idle" }
  | { status: "loading" }
  | { status: "ready"; preview: FilePreview }
  | { status: "error"; error: string };

// Cache generated-file paths per task so switching conversations does not refetch repeatedly.
const taskFilesCache = new Map<string, string[]>();

export function ChatTaskArtifactsPreview({
  taskId,
  initialFiles,
}: {
  taskId: string;
  initialFiles?: string[];
}) {
  const { api, toast } = useAppStore();
  const [files, setFiles] = useState<string[]>(() => {
    const source = initialFiles ?? taskFilesCache.get(taskId) ?? [];
    return source.filter(isPreviewableArtifact);
  });
  const [cards, setCards] = useState<Record<string, CardState>>({});
  const [lightbox, setLightbox] = useState<PreviewLightboxTarget | null>(null);
  const [openingPath, setOpeningPath] = useState<string | null>(null);

  useEffect(() => {
    if (initialFiles) {
      taskFilesCache.set(taskId, initialFiles);
      setFiles(initialFiles.filter(isPreviewableArtifact));
      return;
    }
    const cached = taskFilesCache.get(taskId);
    if (cached) {
      setFiles(cached.filter(isPreviewableArtifact));
      return;
    }
    let cancelled = false;
    void api
      .GetTaskDetail(taskId)
      .then((detail) => {
        if (cancelled || !detail) return;
        const list = detail.generated_files ?? [];
        taskFilesCache.set(taskId, list);
        setFiles(list.filter(isPreviewableArtifact));
      })
      .catch(() => {
        // Silent in chat stream; full error details remain in Task Inspector.
      });
    return () => {
      cancelled = true;
    };
  }, [api, taskId, initialFiles]);

  const loadPreview = useCallback(
    async (path: string) => {
      setCards((prev) => ({ ...prev, [path]: { status: "loading" } }));
      try {
        const preview = await api.PreviewTaskFile(taskId, path);
        if (!preview) throw new Error("未返回预览数据");
        setCards((prev) => ({ ...prev, [path]: { status: "ready", preview } }));
      } catch (caught) {
        setCards((prev) => ({ ...prev, [path]: { status: "error", error: errorMessage(caught) } }));
      }
    },
    [api, taskId],
  );

  // Auto-load all images and up to AUTO_HTML_PREVIEW_LIMIT HTML screenshots.
  useEffect(() => {
    let autoHtmlCount = files.filter((path) => isHtmlArtifact(path) && Boolean(cards[path])).length;
    for (const path of files) {
      if (cards[path]) continue;
      if (isImageArtifact(path)) {
        void loadPreview(path);
      } else if (isHtmlArtifact(path) && autoHtmlCount < AUTO_HTML_PREVIEW_LIMIT) {
        autoHtmlCount += 1;
        void loadPreview(path);
      }
    }
  }, [files, cards, loadPreview]);

  const openFile = async (path: string, reveal: boolean) => {
    setOpeningPath(`${reveal ? "r" : "o"}:${path}`);
    try {
      await api.OpenTaskGeneratedFile(taskId, path, reveal);
    } catch (caught) {
      toast("error", errorMessage(caught));
    } finally {
      setOpeningPath(null);
    }
  };

  if (files.length === 0) return null;

  return (
    <div className="chat-media-grid" aria-label="任务生成文件预览">
      {files.map((path) => {
        const name = fileBaseName(path);
        const isHtml = isHtmlArtifact(path);
        const state = cards[path] ?? { status: "idle" };
        const preview = state.status === "ready" ? state.preview : null;
        const isVisual =
          preview &&
          (preview.kind === "image" || preview.kind === "html_screenshot") &&
          Boolean(preview.data_url);

        return (
          <figure key={path} className={cx("chat-media-card", isHtml && "is-html")}>
            <div className="chat-media-card__head">
              <span className="chat-media-card__badge" title={path}>
                {isHtml ? <Globe size={12} aria-hidden="true" /> : <ImageIcon size={12} aria-hidden="true" />}
                <span>{isHtml ? "HTML 截图" : "图片"}</span>
              </span>
              <span className="chat-media-card__name" title={path}>
                {name}
              </span>
              <div className="chat-media-card__actions">
                <button
                  type="button"
                  className="chat-media-card__btn"
                  title={isHtml ? "重新截图" : "刷新预览"}
                  aria-label={`${isHtml ? "重新截图" : "刷新预览"} ${name}`}
                  disabled={state.status === "loading"}
                  onClick={() => void loadPreview(path)}
                >
                  <RefreshCw size={12} className={state.status === "loading" ? "spin" : undefined} aria-hidden="true" />
                </button>
                <button
                  type="button"
                  className="chat-media-card__btn"
                  title="打开原文件"
                  aria-label={`打开原文件 ${name}`}
                  disabled={openingPath !== null}
                  onClick={() => void openFile(path, false)}
                >
                  <ExternalLink size={12} aria-hidden="true" />
                </button>
                <button
                  type="button"
                  className="chat-media-card__btn"
                  title="在文件夹中查看"
                  aria-label={`在文件夹中查看 ${name}`}
                  disabled={openingPath !== null}
                  onClick={() => void openFile(path, true)}
                >
                  <FolderOpen size={12} aria-hidden="true" />
                </button>
              </div>
            </div>

            {state.status === "loading" ? (
              <div className="chat-media-card__placeholder" role="status">
                <RefreshCw size={16} className="spin" aria-hidden="true" />
                <span>{isHtml ? "正在渲染 HTML 并截图…" : "正在加载图片…"}</span>
              </div>
            ) : state.status === "error" ? (
              <div className="chat-media-card__placeholder is-error">
                <AlertTriangle size={15} aria-hidden="true" />
                <span>{state.error}</span>
                <button
                  type="button"
                  className="chat-media-card__retry"
                  onClick={() => void loadPreview(path)}
                >
                  重试
                </button>
              </div>
            ) : state.status === "idle" ? (
              <div className="chat-media-card__placeholder">
                <Camera size={16} aria-hidden="true" />
                <button
                  type="button"
                  className="chat-media-card__retry"
                  onClick={() => void loadPreview(path)}
                >
                  生成截图预览
                </button>
              </div>
            ) : isVisual && preview ? (
              <button
                type="button"
                className="chat-media-card__media"
                onClick={() => setLightbox({ title: name, preview, taskId, path })}
                aria-label={`放大预览 ${name}`}
              >
                <img src={preview.data_url} alt={name} loading="lazy" />
                <span className="chat-media-card__zoom">
                  <Maximize2 size={13} aria-hidden="true" />
                  放大查看
                </span>
              </button>
            ) : preview ? (
              <button
                type="button"
                className="chat-media-card__fallback"
                onClick={() => setLightbox({ title: name, preview, taskId, path })}
              >
                {preview.warning && (
                  <span className="chat-media-card__warn">
                    <AlertTriangle size={12} aria-hidden="true" />
                    {preview.warning}
                  </span>
                )}
                <pre>{(preview.content || "").slice(0, 320)}</pre>
              </button>
            ) : null}
          </figure>
        );
      })}

      <PreviewLightboxModal target={lightbox} onClose={() => setLightbox(null)} />
    </div>
  );
}
