import { useState, type ReactNode } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { AlertTriangle, Camera, Check, Copy, Maximize2, RefreshCw, X } from "lucide-react";
import type { FilePreview } from "../api/types";
import { copyText, errorMessage } from "../lib/format";
import { useAppStore } from "../store/AppStore";
import { PreviewLightboxModal, type PreviewLightboxTarget } from "./ChatMediaPreview";

const PREVIEWABLE_CODE_LANGS = new Set(["html", "htm", "svg"]);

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
export function MarkdownRenderer({ content, className }: { content: string; className?: string }) {
  const [lightbox, setLightbox] = useState<PreviewLightboxTarget | null>(null);

  return (
    <div className={`markdown-body ${className ?? ""}`}>
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        components={{
          pre: ({ children }) => <>{children}</>,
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
            return <code className={codeClassName || undefined}>{children}</code>;
          },
          img: ({ src, alt }) => (
            <MarkdownImage
              src={typeof src === "string" ? src : undefined}
              alt={typeof alt === "string" ? alt : undefined}
              onOpenLightbox={setLightbox}
            />
          ),
          a: ({ href, children, ...rest }) => {
            const external = /^https?:\/\//i.test(href || "");
            return (
              <a
                href={href}
                {...(external ? { target: "_blank", rel: "noopener noreferrer" } : {})}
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
