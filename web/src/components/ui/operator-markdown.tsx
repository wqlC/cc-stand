import ReactMarkdown from "react-markdown"
import remarkGfm from "remark-gfm"

/** Owner-only text. No external images, embedded HTML or local links. */
export function OperatorMarkdown({ text }: { text: string }) {
  return (
    <div className="prose prose-sm dark:prose-invert mt-2 max-w-none overflow-x-auto [overflow-wrap:anywhere] [&_p]:whitespace-pre-line [&_a]:text-primary text-text-secondary select-text [&_pre]:max-w-full [&_pre]:overflow-x-auto [&_a]:break-all">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        skipHtml
        urlTransform={(url) => /^(https?:\/\/|file:|\/(?!\/)|\.{1,2}\/)/i.test(url) ? url : ""}
        components={{
          img: ({ alt }) => <span>{alt ? `[图片：${alt}]` : "[图片]"}</span>,
          a: ({ href, children }) => href && /^https?:\/\//i.test(href)
            ? <a href={href} target="_blank" rel="noopener noreferrer">{children}</a>
            : <span>{children}{href && <>（<code className="break-all">{href}</code>）</>}</span>,
        }}
      >
        {text}
      </ReactMarkdown>
    </div>
  )
}
