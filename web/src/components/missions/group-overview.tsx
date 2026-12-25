import { useState } from "react"
import { useQueries } from "@tanstack/react-query"
import { api } from "@/api/client"
import { useSubscriptions } from "@/api/queries"
import { useCCList } from "@/api/stands"
import { useStands } from "@/stand/api"
import { Dialog, DialogContent, DialogDescription, DialogTitle, DialogTrigger } from "@/components/ui/dialog"

export function GroupOverview() {
  return <Dialog>
    <DialogTrigger className="text-primary hover:underline">跨群查看</DialogTrigger>
    <DialogContent className="overflow-y-auto">
      <DialogTitle>各群任务</DialogTitle>
      <DialogDescription>只显示已启用的群规则。选择一项，在新标签页打开对应任务板。</DialogDescription>
      <GroupList />
    </DialogContent>
  </Dialog>
}

function GroupList() {
  const groups = useSubscriptions()
  const cc = useCCList({ source_kind: "conversation" })
  const stands = useStands()
  const [page, setPage] = useState(0)
  const [search, setSearch] = useState("")
  const names = new Map(groups.data?.filter(s => s.source.type === "group" && s.enabled !== false).map(s => [s.id, s.name]))
  const choices = cc.rules.filter(r => names.has(r.source.ref) && r.state === "active" && !r.unavailable)
    .map(r => ({ rule: r, title: names.get(r.source.ref) + " · " + (stands.find(s => s.id === r.stand_id)?.name ?? "未命名助手") }))
    .filter(row => row.title.toLowerCase().includes(search.trim().toLowerCase()))
  const rows = choices.slice(page * 5, page * 5 + 5)
  const queries = useQueries({ queries: rows.map(({ rule }) => ({
    queryKey: ["task-overview", rule.source.ref, rule.id, rule.binding_version],
    queryFn: () => api.get<{ tasks: { title: string; state: string }[] }>(
      "/api/missions/assist?" + new URLSearchParams({ subscription_id: rule.source.ref, cc_id: rule.id })),
    retry: false, gcTime: 0, refetchOnWindowFocus: false,
  })) })
  if (cc.error || groups.error) return <p role="alert">无法读取群列表</p>
  return <div className="space-y-3 text-sm">
    <input type="search" aria-label="搜索群或助手" className="w-full rounded-md border border-border bg-surface p-2"
      placeholder="搜索群或助手" value={search} onChange={e => { setSearch(e.target.value); setPage(0) }} />
    {!rows.length && <p>{cc.isPending || groups.isPending ? "读取中…" : "没有符合条件的规则"}</p>}
    {rows.map(({ rule, title }, i) => {
      const q = queries[i]
      const tasks = q.data?.tasks ?? []
      const active = tasks.filter(t => t.state === "open" || t.state === "waiting")
      return <a key={rule.id} className="block rounded-lg border border-border p-3 hover:bg-surface-muted" target="_blank" rel="noopener noreferrer"
        href={"/subscriptions/" + encodeURIComponent(rule.source.ref) + "?" + new URLSearchParams({ side: "tasks", taskCC: rule.id })}>
        <strong>{title}</strong> · {rule.takeover ? "群默认规则" : "额外规则"}
        <p className="text-xs text-text-secondary">{q.isError ? "任务读取失败" : q.isPending ? "读取中…" : "未完成 " + active.length + " / 共 " + tasks.length + " 项"}</p>
        {active.slice(-3).reverse().map((t, j) => <p key={j} className="truncate">{t.title}</p>)}
      </a>
    })}
    {(page > 0 || choices.length > 5) && <div className="flex justify-between">
      <button disabled={!page} onClick={() => setPage(page - 1)}>上一页</button>
      <span>第 {page + 1} 页</span>
      <button disabled={(page + 1) * 5 >= choices.length} onClick={() => setPage(page + 1)}>下一页</button>
    </div>}
  </div>
}
