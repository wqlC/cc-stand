import { useState } from "react"
import { Plus, SlidersHorizontal, Trash2 } from "lucide-react"
import { api } from "@/api/client"
import { Input } from "@/components/ui/input"
import { Button } from "@/components/ui/button"

type Leaf = { contains: string; field?: "content" } |
  { field: "sender_open_id" | "mentioned_open_ids"; in: string[] } |
  { field: "sender_open_id"; not_in: string[] }
type Group = { all: Rule[] } | { any: Rule[] }
type Rule = Leaf | Group
type Sample = { id: string; sender: string; sender_id: string; mentions: string[] | null; time: number; text: string; matched?: boolean; checks?: boolean[] }

function labels(rule: Rule): string[] {
  if ("all" in rule) return rule.all.flatMap(labels)
  if ("any" in rule) return rule.any.flatMap(labels)
  if ("contains" in rule) return ["正文包含「" + rule.contains + "」"]
  if ("not_in" in rule) return ["发送人不在排除名单"]
  return [rule.field === "sender_open_id" ? "发送人在名单中" : "被 @ 人命中名单"]
}

function editable(value: unknown): value is Rule {
  if (!value || typeof value !== "object") return false
  if ("any" in value || "all" in value) {
    const list = "any" in value ? value.any : value.all
    return Array.isArray(list) && list.every(editable)
  }
  if ("contains" in value) return (!("field" in value) || value.field === "content") && typeof value.contains === "string"
  if (!("field" in value)) return false
  return (value.field === "sender_open_id" || value.field === "mentioned_open_ids") && "in" in value && Array.isArray(value.in)
    || value.field === "sender_open_id" && "not_in" in value && Array.isArray(value.not_in)
}

export function advancedError(value: unknown): string {
  if (!editable(value)) return ""
  let count = 0
  function check(node: Rule): string {
    if ("all" in node || "any" in node) {
      const children = "all" in node ? node.all : node.any
      return children.length ? children.map(check).find(Boolean) ?? "" : "请添加条件或移除空组"
    }
    count++
    const words = "contains" in node ? [node.contains] : "in" in node ? node.in : node.not_in
    if (!words.length || words.some(word => !word.trim())) return "请填完整关键词或人员 ID"
    if (words.length > 32) return "每条名单最多 32 人"
    if (!("contains" in node) && words.some(word => word.includes("{me}"))) return "名单请使用实际的 Open ID"
    if (words.some(word => new TextEncoder().encode(word.trim()).length > 512)) return "单项不能超过 512 字节"
    return ""
  }
  const error = check(value)
  return error || (count > 32 ? "高级规则最多 32 个条件" : "")
}

const selectClass = "h-8 min-w-0 max-w-full rounded-md border border-border bg-surface px-2 text-xs"
const actionClass = "inline-flex items-center gap-1 py-1 text-xs font-medium text-primary hover:underline"

function Condition({ node, group, people, update }: {
  node: Leaf; group: boolean; people: Map<string, string>; update: (value: Rule) => void
}) {
  const kind = "contains" in node ? "text" : "not_in" in node ? "exclude" : node.field === "sender_open_id" ? "sender" : "mention"
  const ids = "in" in node ? node.in : "not_in" in node ? node.not_in : []
  const setIDs = (values: string[]) => update(kind === "exclude" ? { field: "sender_open_id", not_in: values }
    : { field: kind === "mention" ? "mentioned_open_ids" : "sender_open_id", in: values })
  const [search, setSearch] = useState("")
  return <div className="min-w-0 flex-1 space-y-2">
    <select className={selectClass} aria-label="条件类型" value={kind} onChange={e => {
      const key = e.target.value
      if (key === "text") update({ contains: "" })
      else if (key === "exclude") update({ field: "sender_open_id", not_in: [] })
      else update({ field: key === "mention" ? "mentioned_open_ids" : "sender_open_id", in: [] })
    }}>
      <option value="text">正文包含</option>
      <option value="sender">发送人 · 属于任意</option>
      <option value="exclude">发送人 · 排除名单</option>
      {(group || kind === "mention") && <option value="mention">被 @ 人 · 包含任意</option>}
    </select>
    {"contains" in node
      ? <Input aria-label="正文包含" placeholder="一个关键词，如 F88" value={node.contains} onChange={e => update({ contains: e.target.value })} />
      : <>
        <Input aria-label="人员 Open ID" placeholder="Open ID，多个用逗号分隔" value={ids.join(",")}
          onChange={e => setIDs(e.target.value.split(/[,，、\n]/))} />
        <div className="flex flex-wrap gap-1">
          {ids.map((id, i) => id.trim() && <button key={i} type="button" title={id} className="max-w-full truncate rounded bg-surface-muted px-2 py-1 text-xs"
            onClick={() => setIDs(ids.filter((_, j) => i !== j))}>{people.get(id.trim()) || id} ×</button>)}
        </div>
        {people.size > 0 && <details>
          <summary className="cursor-pointer text-xs text-primary">从近期人员选择</summary>
          <Input aria-label="查找近期人员" value={search} onChange={e => setSearch(e.target.value)} placeholder="姓名或 Open ID" />
          <div className="max-h-36 overflow-auto">
            {[...people].filter(([id, name]) => (name + id).toLowerCase().includes(search.toLowerCase())).map(([id, name]) =>
              <button type="button" key={id} disabled={ids.some(v => v.trim() === id)} className="block w-full truncate py-1 text-left text-xs hover:text-primary disabled:opacity-40"
                onClick={() => setIDs([...ids.map(v => v.trim()).filter(Boolean), id])}>{name} · {id}</button>)}
          </div>
        </details>}
      </>}
  </div>
}

function Conditions({ node, update, nested, ...props }: {
  node: Group; update: (value: Rule) => void; nested?: boolean; group: boolean; people: Map<string, string>
}) {
  const all = "all" in node
  const rows = all ? node.all : node.any
  const replace = (list: Rule[]) => update(all ? { all: list } : { any: list })
  return <div className="min-w-0 flex-1 space-y-2">
    <select aria-label="条件关系" className={selectClass} value={all ? "all" : "any"}
      onChange={e => update(e.target.value === "all" ? { all: rows } : { any: rows })}>
      <option value="all">满足全部条件（且）</option>
      <option value="any">满足任一条件（或）</option>
    </select>
    {rows.map((row, index) => {
      const change = (next: Rule) => replace(rows.map((r, i) => i === index ? next : r))
      return <div key={index} className="flex items-start gap-1 border-l-2 border-border pl-2">
        {"all" in row || "any" in row ? <Conditions {...props} node={row} update={change} nested />
          : <Condition {...props} node={row} update={change} />}
        <button type="button" aria-label="删除条件" className="p-2 text-text-muted hover:text-destructive"
          onClick={() => replace(rows.filter((_, i) => i !== index))}><Trash2 className="size-4" /></button>
      </div>
    })}
    <div className="flex flex-wrap gap-3">
      <button type="button" className={actionClass} onClick={() => replace([...rows, { contains: "" }])}><Plus className="size-3" />添加条件</button>
      {!nested && <button type="button" className={actionClass} onClick={() => replace([...rows, { any: [{ contains: "" }] }])}><Plus className="size-3" />添加条件组</button>}
    </div>
  </div>
}

export function AdvancedTrigger({ subscriptionId, value, group, onChange, onTemplate }: {
  onTemplate?: (value: Rule) => void
  subscriptionId: string; value: unknown; group: boolean; onChange: (value: Rule | null) => void
}) {
  const [samples, setSamples] = useState<Sample[]>([])
  const [tested, setTested] = useState<unknown>()
  const [loading, setLoading] = useState(false)
  const [failure, setFailure] = useState("")
  async function load(rule?: Rule) {
    setLoading(true)
    setFailure("")
    setTested(undefined)
    try {
      const rows = await api.post<Sample[]>("/api/cc-trigger-preview", { subscription_id: subscriptionId, trigger_match: rule })
      setSamples(rows)
      setTested(rule)
      if (!rows.length) setFailure("当前对话还没有本地历史消息")
    } catch (e) {
      setFailure(e instanceof Error ? e.message : "读取本地消息失败")
    } finally {
      setLoading(false)
    }
  }
  if (value == null) return <div className="flex flex-wrap gap-x-4"><button type="button" className={actionClass} onClick={() => {
    onChange({ all: [{ contains: "" }] })
    void load()
  }}><SlidersHorizontal className="size-4" />添加高级规则</button>
    {onTemplate && <button type="button" className={actionClass} onClick={() => {
      onTemplate({ all: [{ field: "sender_open_id", in: [] }, { field: "mentioned_open_ids", in: [] }, { contains: "" }] })
      void load()
    }}>用「发送人 + 被 @ 人 + 关键词」替换 @ 我</button>}
  </div>
  if (!editable(value)) return <p className="text-xs text-text-secondary">此 CC 含高级表达式，当前只读保留。</p>
  const people = new Map<string, string>()
  for (const m of samples) {
    if (m.sender_id && m.sender && !people.get(m.sender_id)) people.set(m.sender_id, m.sender)
    for (const id of m.mentions ?? []) if (!people.has(id)) people.set(id, "")
  }
  const err = advancedError(value)
  const conditions = labels(value)
  return <section className="space-y-3 rounded-lg border border-border p-3 text-sm" aria-label="高级规则">
    <div className="flex items-center justify-between">
      <strong>高级规则</strong>
      <button type="button" className="text-xs text-destructive" onClick={() => {
        setSamples([])
        setTested(undefined)
        setFailure("")
        onChange(null)
      }}>移除高级规则</button>
    </div>
    <p className="text-xs leading-relaxed text-text-secondary">高级条件和上方设置都要满足。只用高级规则时，上方选「收到新消息时」。每个关键词单独一行。</p>
    {!samples.length && <button type="button" disabled={loading} className={actionClass} onClick={() => void load()}>读取本对话近期人员</button>}
    <Conditions node={"all" in value || "any" in value ? value : { all: [value] }} group={group} people={people} update={onChange} />
    {err && <p className="text-xs text-destructive">{err}</p>}
    <div className="space-y-2 border-t border-border pt-2">
      <Button type="button" size="sm" variant="secondary" disabled={!!err || loading} onClick={() => void load(value)}>{loading ? "读取中…" : "测试高级规则"}</Button>
      {JSON.stringify(value).includes("{me}") && <p className="text-xs text-text-secondary">历史预览仅按正文中的本人姓名判断 {"{me}"}，不含实时 @ 我信号。</p>}
      <p className="text-xs text-text-muted">仅试算最近 50 条本地消息的高级条件，不含上方限制，不调用 AI。</p>
      {failure && <p role="alert" className="text-xs text-destructive">{failure}</p>}
      {tested === value && samples.length > 0 && <div aria-live="polite">
        <strong className="text-xs">命中 {samples.filter(m => m.matched).length} / {samples.length} 条</strong>
        <div className="max-h-60 divide-y divide-border overflow-auto">
          {samples.map(m => <details key={m.id} className="py-2 text-xs">
            <summary className="cursor-pointer truncate"><span className={m.matched ? "text-primary" : "text-text-muted"}>{m.matched ? "命中" : "未命中"}</span> · {m.sender} · {m.text}</summary>
            <div className="space-y-1 break-all py-1 text-text-secondary">
              <p>{new Date(m.time).toLocaleString()} · {m.sender_id}</p>
              <p>被 @ 人：{m.mentions?.join("、") || "无记录"}</p>
              <p>{m.text}</p>
              {m.checks?.map((hit, index) => <p key={index} className={hit ? "text-primary" : "text-text-secondary"}>
                {hit ? "通过" : "未通过"} · {index + 1}. {conditions[index]}
              </p>)}
            </div>
          </details>)}
        </div>
      </div>}
    </div>
  </section>
}
