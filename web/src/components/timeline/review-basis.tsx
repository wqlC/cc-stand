import { OperatorMarkdown } from "@/components/ui/operator-markdown"

/** Operator notes: no images, HTML, local resources or implicit source reads. */
export function ReviewBasis({ basis }: { basis?: string }) {
  if (!basis?.trim()) return null
  return (
    <details open className="mt-2 min-w-0 rounded-md border border-border/60 bg-surface px-3 py-2">
      <summary className="cursor-pointer text-xs font-medium text-text-secondary focus-visible:outline-primary">
        AI 生成依据
        <span className="ml-2 font-normal text-text-muted">仅供审核，不随回复发送</span>
      </summary>
      <OperatorMarkdown text={basis} />
    </details>
  )
}
