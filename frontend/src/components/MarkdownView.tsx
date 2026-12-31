import { useState, type ReactNode } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { Check, Copy } from "lucide-react";
import { copyText } from "../lib/format";

function CodeBlock({ code, language }: { code: string; language?: string }) {
  const [copied, setCopied] = useState<"idle" | "ok" | "fail">("idle");
  const handleCopy = async () => {
    const ok = await copyText(code);
    setCopied(ok ? "ok" : "fail");
    window.setTimeout(() => setCopied("idle"), 1800);
  };
  return (
    <div className="code-block">
      <div className="code-block__bar">
        <span className="code-block__lang">{language || "text"}</span>
        <button type="button" className="code-block__copy" onClick={handleCopy} aria-label="复制代码">
          {copied === "ok" ? <Check size={13} aria-hidden="true" /> : <Copy size={13} aria-hidden="true" />}
          {copied === "ok" ? "已复制" : copied === "fail" ? "复制失败" : "复制"}
        </button>
      </div>
      <pre>
        <code className={language ? `language-${language}` : undefined}>{code}</code>
      </pre>
    </div>
  );
}

/** Markdown is rendered without raw HTML, so model/tool output cannot inject markup. */
export function MarkdownRenderer({ content, className }: { content: string; className?: string }) {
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
              return <CodeBlock code={text} language={match?.[1]} />;
            }
            return <code className={codeClassName || undefined}>{children}</code>;
          },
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
    </div>
  );
}

export function MarkdownInline({ children }: { children: ReactNode }) {
  return <span className="markdown-inline">{children}</span>;
}
