import { Children, Fragment, useState, type ReactNode } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { AlertTriangle, Camera, Check, Copy, ExternalLink, FolderOpen, Maximize2, RefreshCw, X } from "lucide-react";
import type { FilePreview } from "../api/types";
import { copyText, errorMessage } from "../lib/format";
import { useAppStore } from "../store/AppStore";
import { fileBaseName, PreviewLightboxModal, type PreviewLightboxTarget } from "./ChatMediaPreview";

const PREVIEWABLE_CODE_LANGS = new Set(["html", "htm", "svg"]);
const WINDOWS_FILE_PATH_RE = /[A-Za-z]:\\(?:[^\\/:*?"<>|\r\n`]+\\)+[^\\/:*?"<>|\r\n`]+\.[A-Za-z0-9]{1,10}/g;

function isExactWindowsFilePath(text: string): boolean {
  const trimmed = text.trim();
  const re = new RegExp(`^${WINDOWS_FILE_PATH_RE.source}$`);
  return re.test(trimmed);
}

function LocalFileChip({ path, taskId }: { path: string; taskId?: string }) {
  const { api, toast } = useAppStore();
  const [busy, setBusy] = useState<"open" | "reveal" | null>(null);
  const name = fileBaseName(path);

  const handleOpen = async (reveal: boolean) => {
    if (!taskId || busy !== null) return;
    setBusy(reveal ? "reveal" : "open");
    try {
      await api.OpenTaskGeneratedFile(taskId, path, reveal);
    } catch (caught) {
      toast("error", errorMessage(caught));
    } finally {
      setBusy(null);
    }
  };

  return (
    <span className="local-file-chip" title={path}>
      <span className="local-file-chip__name">{name}</span>
      {taskId && (
        <span className="local-file-chip__actions">
          <button
            type="button"
            className="local-file-chip__btn"
            title="打开文件"
            aria-label={`打开文件 ${name}`}
            disabled={busy !== null}
            onClick={() => void handleOpen(false)}
          >
            {busy === "open" ? (
              <RefreshCw size={12} className="spin" aria-hidden="true" />
            ) : (
              <ExternalLink size={12} aria-hidden="true" />
            )}
          </button>
          <button
            type="button"
            className="local-file-chip__btn"
            title="在文件夹中查看"
            aria-label={`在文件夹中查看 ${name}`}
            disabled={busy !== null}
            onClick={() => void handleOpen(true)}
          >
            {busy === "reveal" ? (
              <RefreshCw size={12} className="spin" aria-hidden="true" />
            ) : (
              <FolderOpen size={12} aria-hidden="true" />
            )}
          </button>
        </span>
      )}
    </span>
  );
}

function replaceTextFilePaths(text: string, taskId?: string): ReactNode {
  WINDOWS_FILE_PATH_RE.lastIndex = 0;
  const parts: ReactNode[] = [];
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = WINDOWS_FILE_PATH_RE.exec(text)) !== null) {
    if (match.index > lastIndex) {
      parts.push(text.slice(lastIndex, match.index));
    }
    const matchedPath = match[0];
    parts.push(<LocalFileChip key={`${match.index}-${matchedPath}`} path={matchedPath} taskId={taskId} />);
    lastIndex = match.index + matchedPath.length;
  }
  if (lastIndex === 0) return text;
  if (lastIndex < text.length) {
    parts.push(text.slice(lastIndex));
  }
  return parts;
}

function renderWithFileChips(children: ReactNode, taskId?: string): ReactNode {
  return Children.map(children, (child, index) => {
    if (typeof child === "string") {
      return <Fragment key={index}>{replaceTextFilePaths(child, taskId)}</Fragment>;
    }
    return child;
  });
}

function CodeBlock({
  code,
  language,
  onOpenLightbox,
}: {
  code: string;
  language?: string;
  onOpenLightbox: (target: PreviewLightboxTarget) => void;
}) {
  const { api } = useAppStore();
  const [copied, setCopied] = useState<"idle" | "ok" | "fail">("idle");
  const [shotOpen, setShotOpen] = useState(false);
  const [shotLoading, setShotLoading] = useState(false);
  const [shotPreview, setShotPreview] = useState<FilePreview | null>(null);
  const [shotError, setShotError] = useState<string | null>(null);

  const normalizedLang = (language || "").toLowerCase();
  const canScreenshot = PREVIEWABLE_CODE_LANGS.has(normalizedLang);

  const handleCopy = async () => {
    const ok = await copyText(code);
    setCopied(ok ? "ok" : "fail");
    window.setTimeout(() => setCopied("idle"), 1800);
  };

  const captureScreenshot = async () => {
    setShotOpen(true);
    setShotLoading(true);
    setShotError(null);
    try {
      const result = await api.ScreenshotHTMLSnippet(code);
      if (!result || !result.data_url) throw new Error("未能生成有效的截图预览");
      setShotPreview(result);
    } catch (caught) {
      setShotError(errorMessage(caught));
    } finally {
      setShotLoading(false);
    }
  };

  return (
    <div className="code-block">
      <div className="code-block__bar">
        <span className="code-block__lang">{language || "text"}</span>
        <div className="code-block__actions">
          {canScreenshot && (
            <button
              type="button"
              className="code-block__action"
              onClick={() => {
                if (shotOpen && shotPreview && !shotLoading) {
                  setShotOpen(false);
                } else {
                  void captureScreenshot();
                }
              }}
              aria-label="截图预览"
              disabled={shotLoading}
            >
              {shotLoading ? (
                <RefreshCw size={13} className="spin" aria-hidden="true" />
              ) : (
                <Camera size={13} aria-hidden="true" />
              )}
              {shotLoading ? "截图中…" : shotOpen && shotPreview ? "收起预览" : "截图预览"}
            </button>
          )}
          <button type="button" className="code-block__copy" onClick={handleCopy} aria-label="复制代码">
            {copied === "ok" ? <Check size={13} aria-hidden="true" /> : <Copy size={13} aria-hidden="true" />}
            {copied === "ok" ? "已复制" : copied === "fail" ? "复制失败" : "复制"}
          </button>
        </div>
      </div>
      <pre>
        <code className={language ? `language-${language}` : undefined}>{code}</code>
      </pre>
      {canScreenshot && shotOpen && (
        <div className="code-shot">
          <div className="code-shot__bar">
            <span>{normalizedLang === "svg" ? "SVG 截图预览" : "HTML 截图预览"}</span>
            <div className="code-shot__btns">
              <button
                type="button"
                className="code-shot__btn"
                title="重新截图"
                aria-label="重新截图"
                disabled={shotLoading}
                onClick={() => void captureScreenshot()}
              >
                <RefreshCw size={12} className={shotLoading ? "spin" : undefined} aria-hidden="true" />
              </button>
              <button
                type="button"
                className="code-shot__btn"
                title="关闭预览"
                aria-label="关闭截图预览"
                onClick={() => setShotOpen(false)}
              >
                <X size={12} aria-hidden="true" />
              </button>
            </div>
          </div>
          {shotLoading ? (
            <div className="code-shot__status" role="status">
              <RefreshCw size={15} className="spin" aria-hidden="true" />
              <span>正在使用无头浏览器渲染并截图…</span>
            </div>
          ) : shotError ? (
            <div className="code-shot__status is-error" role="alert">
              <AlertTriangle size={14} aria-hidden="true" />
              <span>{shotError}</span>
            </div>
          ) : shotPreview?.data_url ? (
            <button
              type="button"
              className="code-shot__img-btn"
              onClick={() =>
                onOpenLightbox({
                  title: normalizedLang === "svg" ? "SVG 截图预览" : "HTML 截图预览",
                  preview: shotPreview,
                })
              }
              aria-label="放大查看截图预览"
            >
              <img src={shotPreview.data_url} alt="HTML 截图预览" />
              <span className="chat-media-card__zoom">
                <Maximize2 size={13} aria-hidden="true" />
                放大查看
              </span>
            </button>
          ) : null}
        </div>
      )}
    </div>
  );
}

function MarkdownImage({
  src,
  alt,
  onOpenLightbox,
}: {
  src?: string;
  alt?: string;
  onOpenLightbox: (target: PreviewLightboxTarget) => void;
}) {
  const [failed, setFailed] = useState(false);
  const safeSrc = (src || "").trim();
  const isRenderable = /^(https?:\/\/|data:image\/)/i.test(safeSrc);

  if (!safeSrc || !isRenderable || failed) {
    return (
      <span className="md-image-fallback" role="img" aria-label={alt || "图片无法直接预览"}>
        <AlertTriangle size={13} aria-hidden="true" />
        <span>{alt || safeSrc || "图片无法直接预览"}</span>
      </span>
    );
  }

  return (
    <button
      type="button"
      className="md-image-btn"
      onClick={() =>
        onOpenLightbox({
          title: alt || "图片预览",
          preview: {
            kind: "image",
            name: alt || "image",
            mime_type: "image/*",
            data_url: safeSrc,
            size_bytes: 0,
          },
        })
      }
      aria-label={`放大预览图片 ${alt || ""}`}
    >
      <img src={safeSrc} alt={alt || ""} loading="lazy" onError={() => setFailed(true)} />
    </button>
  );
}

/** Markdown is rendered without raw HTML, so model/tool output cannot inject markup. */
export function MarkdownRenderer({
  content,
  className,
  taskId,
}: {
  content: string;
  className?: string;
  taskId?: string;
}) {
  const { api, toast } = useAppStore();
  const [lightbox, setLightbox] = useState<PreviewLightboxTarget | null>(null);

  return (
    <div className={`markdown-body ${className ?? ""}`}>
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        components={{
          pre: ({ children }) => <>{children}</>,
          p: ({ children }) => <p>{renderWithFileChips(children, taskId)}</p>,
          li: ({ children }) => <li>{renderWithFileChips(children, taskId)}</li>,
          td: ({ children }) => <td>{renderWithFileChips(children, taskId)}</td>,
          strong: ({ children }) => <strong>{renderWithFileChips(children, taskId)}</strong>,
          code: ({ className: codeClassName, children }) => {
            const text = String(children ?? "").replace(/\n$/, "");
            const match = /language-([\w-]+)/.exec(codeClassName || "");
            if (match || text.includes("\n")) {
              return (
                <CodeBlock
                  code={text}
                  language={match?.[1]}
                  onOpenLightbox={setLightbox}
                />
              );
            }
            if (isExactWindowsFilePath(text)) {
              return <LocalFileChip path={text.trim()} taskId={taskId} />;
            }
            return <code className={codeClassName || undefined}>{children}</code>;
          },
          img: ({ src, alt }) => (
            <MarkdownImage
              src={typeof src === "string" ? src : undefined}
              alt={typeof alt === "string" ? alt : undefined}
              onOpenLightbox={setLightbox}
            />
          ),
          a: ({ href, children, onClick, ...rest }) => {
            const url = (href || "").trim();
            const external = /^https?:\/\//i.test(url);
            return (
              <a
                href={href}
                {...(external ? { target: "_blank", rel: "noopener noreferrer" } : {})}
                onClick={(event) => {
                  onClick?.(event);
                  if (!external || event.defaultPrevented) return;
                  event.preventDefault();
                  void api.openExternalUrl(url).catch((caught) => {
                    toast("error", errorMessage(caught));
                  });
                }}
                {...rest}
              >
                {children}
              </a>
            );
          },
          table: ({ children }) => (
            <div className="md-table-wrap">
              <table>{children}</table>
            </div>
          ),
        }}
      >
        {content}
      </ReactMarkdown>
      <PreviewLightboxModal target={lightbox} onClose={() => setLightbox(null)} />
    </div>
  );
}

export function MarkdownInline({ children }: { children: ReactNode }) {
  return <span className="markdown-inline">{children}</span>;
}
