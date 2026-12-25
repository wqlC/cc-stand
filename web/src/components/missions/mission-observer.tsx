import { useState } from "react"
import { useQuery } from "@tanstack/react-query"
import { api } from "@/api/client"
import { useCCList } from "@/api/stands"
import { useStands } from "@/stand/api"
import { useAppStore } from "@/stores/app-store"
import { GroupOverview } from "./group-overview"
import { MissionBoard } from "./mission-board"

const labels = { known: "已有事项", new: "可能是新问题", attach: "可能属于已有任务", review: "待确认", ignore: "可忽略" }
interface Observation {
  truncated: boolean
  suggestions: { message_id: string; item_id?: string; at_ms?: number; action: keyof typeof labels; group?: string; reason: string }[]
}

export function MissionObserver({ subscriptionId, initialCC }: { subscriptionId: string; initialCC?: string }) {
  const [selected, setSelected] = useState(initialCC)
  const stands = useStands()
  const focus = useAppStore(state => state.setFocusedInboxId)
  const { rules, error, isPending } = useCCList({ source_ref: subscriptionId })
  const choices = rules.filter(r => r.state === "active" && !r.unavailable && r.source.ref === subscriptionId)
  const cc = selected ? choices.find(r => r.id === selected) : choices.find(r => r.takeover) ?? choices[0]
  const extra = choices.filter(r => !r.takeover)
  const label = (r: typeof choices[number]) => (stands.find(s => s.id === r.stand_id)?.name ?? "未命名助手") +
    " · " + (r.takeover ? "群默认规则" : "额外规则 " + (extra.indexOf(r) + 1))
  const result = useQuery({
    queryKey: ["mission-observe", subscriptionId, cc?.id, cc?.binding_version],
    queryFn: () => api.get<Observation>(`/api/missions/observe?${new URLSearchParams({ subscription_id: subscriptionId, cc_id: cc!.id })}`),
    enabled: !!cc,
    refetchInterval: 10000,
    retry: false,
    gcTime: 0,
  })
  return (
    <div className="space-y-3 p-4 text-xs leading-5">
      <div className="flex items-center justify-between">
        <label className="text-sm font-medium" htmlFor="board-rule">助手和规则</label>
        <GroupOverview />
      </div>
      {error ? <p role="alert">无法读取 CC</p> : isPending ? <p>加载 CC…</p> : !choices.length ? <p>没有可用的 CC</p> : (
        <select id="board-rule" className="h-8 w-full rounded-md border border-border bg-surface px-2" value={cc?.id ?? ""} onChange={e => setSelected(e.target.value)}>
          {!cc && <option value="">原规则不可用，请重新选择</option>}
          {choices.map(r => <option key={r.id} value={r.id}>{label(r)}</option>)}
        </select>
      )}
      {cc && (result.error && !result.data ? <p role="alert">无法读取触发消息，请核对群和规则是否启用。</p> : result.isPending ? <p>读取中…</p> : (
        <>
          {result.error && <p role="alert">触发消息更新失败，暂时显示上次结果。</p>}
          <MissionBoard ruleName={label(cc)} key={cc.id + cc.binding_version} subscriptionId={subscriptionId} ccId={cc.id} rows={result.data.suggestions} />
          <details className="border-t border-border pt-3">
            <summary className="cursor-pointer font-medium">查看触发消息 · {result.data.suggestions.length} 条</summary>
            <p className="my-2 text-text-muted">只显示触发这条规则且仍可整理的消息，最多 200 条，不含已归档消息。以下是初步建议，实际归属见整理记录。</p>
            <ol className="max-h-72 overflow-auto">
              {result.data.suggestions.slice().reverse().map(row => (
                <li key={row.message_id} className="border-t border-border py-2">
                  <div className="flex flex-wrap gap-x-2">
                    <strong className={row.action === "review" ? "text-amber-600" : "text-primary"}>{labels[row.action]}</strong>
                    <span className="break-all">{row.group}</span>
                    {row.item_id && <button type="button" className="ml-auto text-primary hover:underline" onClick={() => focus(row.item_id!)}>查看原始处理记录</button>}
                  </div>
                  <div>{row.reason}</div>
                  <div className="truncate text-text-muted">{row.at_ms ? new Date(row.at_ms).toLocaleString() : ""}</div>
                </li>
              ))}
            </ol>
          </details>
        </>
      ))}
    </div>
  )
}
