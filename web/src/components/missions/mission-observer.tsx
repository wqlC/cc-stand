import { useState } from "react"
import { useQuery } from "@tanstack/react-query"
import { api } from "@/api/client"
import { useCCList } from "@/api/stands"
import { useStands } from "@/stand/api"
import { useAppStore } from "@/stores/app-store"
import { MissionBoard } from "./mission-board"

const labels = { known: "已有事项", new: "建议新组", attach: "建议关联", review: "待确认", ignore: "可忽略" }
interface Observation {
  truncated: boolean
  suggestions: { message_id: string; item_id?: string; at_ms?: number; action: keyof typeof labels; group?: string; reason: string }[]
}

export function MissionObserver({ subscriptionId }: { subscriptionId: string }) {
  const [open, setOpen] = useState(false)
  return (
    <details className="mb-4 rounded-md border border-border p-3 text-xs" onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary className="cursor-pointer font-medium text-primary">任务归属观察与自动归单</summary>
      {open && <ObservationList key={subscriptionId} subscriptionId={subscriptionId} />}
    </details>
  )
}

function ObservationList({ subscriptionId }: { subscriptionId: string }) {
  const [selected, setSelected] = useState("")
  const stands = useStands()
  const focus = useAppStore(state => state.setFocusedInboxId)
  const { rules, error, isPending } = useCCList({ source_ref: subscriptionId })
  const choices = rules.filter(r => r.state === "active" && !r.unavailable && r.source.ref === subscriptionId)
  const cc = choices.find(r => r.id === selected)
  const result = useQuery({
    queryKey: ["mission-observe", subscriptionId, selected, cc?.binding_version],
    queryFn: () => api.get<Observation>(`/api/missions/observe?${new URLSearchParams({ subscription_id: subscriptionId, cc_id: selected })}`),
    enabled: !!cc,
    refetchInterval: 10000,
    retry: false,
    gcTime: 0,
  })
  return (
    <div className="mt-2 space-y-2 leading-5">
      <p className="text-text-muted">按引用和编号观察本群已触发的输入，每 10 秒更新。临时分组不建单、不发消息，原助手仍照常运行。</p>
      {error ? <p role="alert">无法读取 CC</p> : isPending ? <p>加载 CC…</p> : !choices.length ? <p>没有可用的 CC</p> : (
        <select aria-label="选择观察的 CC" className="h-8 w-full rounded-md border border-border bg-surface px-2" value={cc?.id ?? ""} onChange={e => setSelected(e.target.value)}>
          <option value="">选择观察的 CC</option>
          {choices.map(r => <option key={r.id} value={r.id}>{stands.find(s => s.id === r.stand_id)?.name ?? r.stand_id} · {r.takeover ? "接管" : "叠加"} · {r.id}</option>)}
        </select>
      )}
      {cc && (result.error ? <p role="alert">观察不可用，请核对群和 CC 状态。</p> : result.isPending ? <p>读取中…</p> : (
        <>
          <p className="text-text-muted">{result.data.truncated ? "仅显示最近 200 条" : `常驻窗口内共 ${result.data.suggestions.length} 条`} · 最新在前</p>
          <MissionBoard key={cc.id + cc.binding_version} subscriptionId={subscriptionId} ccId={cc.id} rows={result.data.suggestions} />
          <ol className="max-h-72 overflow-auto">
            {result.data.suggestions.slice().reverse().map(row => (
              <li key={row.message_id} className="border-t border-border py-2">
                <div className="flex flex-wrap gap-x-2">
                  <strong className={row.action === "review" ? "text-amber-600" : "text-primary"}>{labels[row.action]}</strong>
                  <span className="break-all">{row.group}</span>
                  {row.item_id && <button type="button" className="ml-auto text-primary hover:underline" onClick={() => focus(row.item_id!)}>查看原轮次</button>}
                </div>
                <div>{row.reason}</div>
                <div className="truncate text-text-muted" title={row.message_id}>{row.at_ms ? new Date(row.at_ms).toLocaleString() : ""} · {row.message_id}</div>
              </li>
            ))}
          </ol>
        </>
      ))}
    </div>
  )
}
