import { useMemo, useState } from "react"
import { useQuery } from "@tanstack/react-query"
import { Dialog, DialogContent, DialogDescription, DialogTitle, DialogTrigger } from "@/components/ui/dialog"
import { Check, Plus, SlidersHorizontal, Trash2 } from "lucide-react"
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
    if (!words.length || words.some(word => !word.trim())) return "请填写关键词或选择人员"
    if (words.length > 32) return "每条名单最多 32 人"
    if (!("contains" in node) && words.some(word => word.includes("{me}"))) return "请从群成员中选择"
    if (words.some(word => new TextEncoder().encode(word.trim()).length > 512)) return "单项不能超过 512 字节"
    return ""
  }
  const error = check(value)
  return error || (count > 32 ? "高级规则最多 32 个条件" : "")
}

const selectClass = "h-8 min-w-0 max-w-full rounded-md border border-border bg-surface px-2 text-xs"
const actionClass = "inline-flex items-center gap-1 py-1 text-xs font-medium text-primary hover:underline"

type Member = { id: string; name: string; aliases?: string[] }
type Directory = Map<string, string>

function memberNames(members: Member[]): Directory {
  const names = new Map<string, string>()
  const count = new Map<string, number>()
  for (const member of members) {
    const name = [member.name || "未命名成员", ...member.aliases ?? []].join(" · ")
    count.set(name, (count.get(name) ?? 0) + 1)
  }
  const seen = new Map<string, number>()
  for (const member of members) {
    const name = [member.name || "未命名成员", ...member.aliases ?? []].join(" · ")
    const index = (seen.get(name) ?? 0) + 1
    seen.set(name, index)
    names.set(member.id, count.get(name)! > 1 ? name + "（同名 " + index + "）" : name)
  }
  return names
}

function summary(rule: Rule, people: Directory, nested = false): string {
  if ("all" in rule || "any" in rule) {
    const all = "all" in rule
    const text = (all ? rule.all : rule.any).map(child => summary(child, people, true)).join(all ? " 且 " : " 或 ")
    return nested ? "（" + text + "）" : text
  }
  if ("contains" in rule) return "包含「" + rule.contains + "」"
  const ids = "in" in rule ? rule.in : rule.not_in
  const label = "not_in" in rule ? "排除发送人" : rule.field === "sender_open_id" ? "发送人" : "被 @ 人"
  return label + "（" + ids.map(id => people.get(id.trim()) || "未解析成员").join("、") + "）"
}

function MemberPicker({ people, ids, setIDs }: { people: Directory; ids: string[]; setIDs: (next: string[]) => void }) {
  const [search, setSearch] = useState("")
  const [open, setOpen] = useState(false)
  const selected = ids.map(id => id.trim())
  const hits = open ? [...people].filter(([, name]) => name.toLowerCase().includes(search.trim().toLowerCase())) : []
  const toggle = (id: string) => setIDs(selected.includes(id) ? ids.filter(v => v.trim() !== id) : [...ids, id])
  return <div className="min-w-0 space-y-2" onBlur={e => {
    if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setOpen(false)
  }}>
    {ids.length > 0 && <div className="flex flex-wrap gap-1.5">
      {ids.map((id, index) => <button type="button" key={index} className="max-w-full truncate rounded-md bg-primary/10 px-2 py-1 text-xs text-primary"
        onClick={() => toggle(id.trim())}>{people.get(id.trim()) || "未解析成员 " + (index + 1)} ×</button>)}
    </div>}
    <Input aria-label="搜索群成员" placeholder="搜索姓名、昵称或群昵称" value={search}
      onFocus={() => setOpen(true)} onClick={() => setOpen(true)}
      onChange={e => { setSearch(e.target.value); setOpen(true) }} />
    {open && <div className="max-h-44 overflow-y-auto rounded-md border border-border bg-surface p-1">
      {hits.length === 0 && <p className="p-2 text-xs text-text-muted">没有匹配的成员</p>}
      {hits.map(([id, name]) => <button key={id} type="button" aria-pressed={selected.includes(id)}
        disabled={!selected.includes(id) && ids.length >= 32}
        onMouseDown={e => e.preventDefault()}
        onClick={() => { toggle(id); setSearch("") }}
        className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-sm hover:bg-surface-muted aria-pressed:text-primary disabled:opacity-50">
        <span className="truncate">{name}</span>{selected.includes(id) && <Check className="size-4 shrink-0" />}
      </button>)}
    </div>}
  </div>
}

function Condition({ node, group, people, update }: {
  node: Leaf; group: boolean; people: Directory; update: (value: Rule) => void
}) {
  const kind = "contains" in node ? "text" : "not_in" in node ? "exclude" : node.field === "sender_open_id" ? "sender" : "mention"
  const ids = "in" in node ? node.in : "not_in" in node ? node.not_in : []
  const setIDs = (values: string[]) => update(kind === "exclude" ? { field: "sender_open_id", not_in: values }
    : { field: kind === "mention" ? "mentioned_open_ids" : "sender_open_id", in: values })
  return <div className="grid min-w-0 flex-1 items-start gap-2 sm:grid-cols-[10rem_minmax(0,1fr)]">
    <select className={selectClass} aria-label="条件类型" value={kind} onChange={e => {
      const key = e.target.value
      if (key === "text") update({ contains: "" })
      else if (key === "exclude") update({ field: "sender_open_id", not_in: [] })
      else update({ field: key === "mention" ? "mentioned_open_ids" : "sender_open_id", in: [] })
    }}>
      <option value="text">正文包含</option>
      {(group || kind !== "text") && <>
        <option value="sender">发送人 · 属于任意</option>
        <option value="exclude">发送人 · 排除名单</option>
        <option value="mention">被 @ 人 · 包含任意</option>
      </>}
    </select>
    {"contains" in node
      ? <Input aria-label="正文包含" placeholder="一个关键词，如 F88" value={node.contains} onChange={e => update({ contains: e.target.value })} />
      : <MemberPicker people={people} ids={ids} setIDs={setIDs} />}
  </div>
}

function Conditions({ node, update, nested, ...props }: {
  node: Group; update: (value: Rule) => void; nested?: boolean; group: boolean; people: Directory
}) {
  const all = "all" in node
  const rows = all ? node.all : node.any
  const replace = (list: Rule[]) => update(all ? { all: list } : { any: list })
  const level = nested ? "组内" : "最外层"
  return <div className={"min-w-0 flex-1 space-y-2 " + (nested ? "rounded-lg border border-border bg-surface-muted/50 p-3" : "")}>
    <div className="flex flex-wrap items-center gap-2 pb-1">
      <span className="text-xs font-medium text-text-secondary">{level}关系</span>
      <select aria-label={level + "关系"} className={selectClass} value={all ? "all" : "any"}
        onChange={e => update(e.target.value === "all" ? { all: rows } : { any: rows })}>
        <option value="all">且 · 全部满足</option>
        <option value="any">或 · 任一满足</option>
      </select>
    </div>
    {rows.map((row, index) => {
      const change = (next: Rule) => replace(rows.map((r, i) => i === index ? next : r))
      const isGroup = "all" in row || "any" in row
      return <div key={index} className="space-y-2">
        {index > 0 && <div className="flex items-center gap-2 text-xs font-medium">
          <span className={"rounded px-2 py-0.5 " + (all ? "bg-primary/10 text-primary" : "bg-amber-500/15 text-amber-700 dark:text-amber-300")}>{all ? "且" : "或"}</span>
          <span className="h-px flex-1 bg-border" />
        </div>}
        <div className="flex items-start gap-1">
          {isGroup ? <Conditions {...props} node={row} update={change} nested />
            : <Condition {...props} node={row} update={change} />}
          <button type="button" aria-label={isGroup ? "删除条件组" : "删除条件"} className="p-2 text-text-muted hover:text-destructive"
            onClick={() => replace(rows.filter((_, i) => i !== index))}><Trash2 className="size-4" /></button>
        </div>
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
  const [draft, setDraft] = useState<Rule | null>(null)
  const [template, setTemplate] = useState(false)
  const directory = useQuery({
    queryKey: ["cc-group-members", subscriptionId],
    queryFn: () => api.get<Member[]>("/api/cc-group-members?subscription_id=" + encodeURIComponent(subscriptionId)),
    enabled: group && (!!draft || editable(value)),
    retry: false, gcTime: 0, staleTime: 60_000, refetchOnWindowFocus: false,
  })
  const people = useMemo(() => memberNames(directory.data ?? []), [directory.data])
  if (value != null && !editable(value)) return <p className="text-xs text-text-secondary">此 CC 含高级表达式，当前只读保留。</p>
  const err = advancedError(draft)
  return <Dialog open={draft !== null} onOpenChange={open => {
    if (!open) setDraft(null)
    else {
      setTemplate(false)
      setDraft(value ?? { all: [{ contains: "" }] })
    }
  }}>
    <div className="space-y-2 rounded-lg border border-border bg-surface-muted/40 p-3">
      <div className="flex items-center justify-between gap-2">
        <span className="text-sm font-medium">高级规则</span>
        <DialogTrigger asChild><Button type="button" variant="secondary" size="sm">
          <SlidersHorizontal className="size-4" />{value ? "编辑高级规则" : "配置高级规则"}
        </Button></DialogTrigger>
      </div>
      <p className="break-words text-xs leading-relaxed text-text-secondary">{value ? summary(value, people) : group ? "可组合发送人、真实 @ 和关键词条件" : "可组合多个关键词条件"}</p>
    </div>
    {draft && <DialogContent className="w-[calc(100%_-_1.5rem)] max-w-2xl gap-0 overflow-hidden p-0" onKeyDown={e => {
      if (e.key === "Enter" && e.target instanceof HTMLInputElement) e.preventDefault()
    }}>
      <div className="space-y-1 border-b border-border px-5 py-4">
        <DialogTitle>高级规则</DialogTitle>
        <DialogDescription>{template ? "应用后将替换「有人 @ 我时」，上方发送人范围仍然有效。" : "需同时满足 CC 的基础设置。最外层决定各组之间的关系。"}</DialogDescription>
      </div>
      <div className="min-h-0 space-y-4 overflow-y-auto p-5 text-sm">
        {onTemplate && !template && !value && "all" in draft && draft.all.length === 1 && "contains" in draft.all[0] && draft.all[0].contains === "" &&
          <button type="button" className={actionClass} onClick={() => {
            setTemplate(true)
            setDraft({ all: [{ field: "sender_open_id", in: [] }, { field: "mentioned_open_ids", in: [] }, { contains: "" }] })
          }}>用「发送人 + 被 @ 人 + 关键词」替换 @ 我</button>}
        {group && <div className="flex items-center justify-between gap-2 text-xs text-text-secondary">
          {directory.isFetching ? "正在读取群成员…" : directory.isError ? "无法读取完整群成员，已保留原选择" : "本群通讯录 · " + people.size + " 人"}
          <button type="button" className={actionClass} disabled={directory.isFetching} onClick={() => void directory.refetch()}>刷新名单</button>
        </div>}
        <Conditions node={"all" in draft || "any" in draft ? draft : { all: [draft] }} group={group} people={people} update={setDraft} />
        {!err && <p className="break-words rounded-md bg-surface-muted p-3 text-xs leading-relaxed">{summary(draft, people)}</p>}
        <Preview value={draft} people={people} subscriptionId={subscriptionId} />
      </div>
      <div className="flex flex-wrap items-center gap-2 border-t border-border px-5 py-3">
        {value && <button type="button" className="text-xs text-destructive" onClick={() => { onChange(null); setDraft(null) }}>移除高级规则</button>}
        <span className="min-w-0 flex-1 text-xs text-text-secondary">{err || "应用后请保存 CC"}</span>
        <Button type="button" variant="ghost" onClick={() => setDraft(null)}>取消</Button>
        <Button type="button" disabled={!!err} onClick={() => {
          if (template && onTemplate) onTemplate(draft)
          else onChange(draft)
          setDraft(null)
        }}>应用</Button>
      </div>
    </DialogContent>}
  </Dialog>
}

function Preview({ value, people, subscriptionId }: { value: Rule; people: Directory; subscriptionId: string }) {
  const [samples, setSamples] = useState<Sample[]>([])
  const [tested, setTested] = useState<unknown>()
  const [loading, setLoading] = useState(false)
  const [failure, setFailure] = useState("")
  async function load(rule: Rule) {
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
  const err = advancedError(value)
  const conditions = labels(value)
  return <div className="space-y-2 border-t border-border pt-2">
      <Button type="button" size="sm" variant="secondary" disabled={!!err || loading} onClick={() => void load(value)}>{loading ? "读取中…" : "测试高级规则"}</Button>
      {JSON.stringify(value).includes("{me}") && <p className="text-xs text-text-secondary">历史预览仅按正文中的本人姓名判断 {"{me}"}，不含实时 @ 我信号。</p>}
      <p className="text-xs text-text-muted">仅试算最近 50 条本地消息的高级条件，不含上方限制，不调用 AI。</p>
      {failure && <p role="alert" className="text-xs text-destructive">{failure}</p>}
      {tested === value && samples.length > 0 && <div aria-live="polite">
        <strong className="text-xs">命中 {samples.filter(m => m.matched).length} / {samples.length} 条</strong>
        <div className="max-h-60 divide-y divide-border overflow-auto">
          {samples.map(m => <details key={m.id} className="py-2 text-xs">
            <summary className="cursor-pointer truncate"><span className={m.matched ? "text-primary" : "text-text-muted"}>{m.matched ? "命中" : "未命中"}</span> · {people.get(m.sender_id) || (m.sender && m.sender !== m.sender_id ? m.sender : "未解析成员")} · {m.text}</summary>
            <div className="space-y-1 break-all py-1 text-text-secondary">
              <p>{new Date(m.time).toLocaleString()}</p>
              <p>被 @ 人：{m.mentions?.map(id => people.get(id) || "未解析成员").join("、") || "无记录"}</p>
              <p>{m.text}</p>
              {m.checks?.map((hit, index) => <p key={index} className={hit ? "text-primary" : "text-text-secondary"}>
                {hit ? "通过" : "未通过"} · {index + 1}. {conditions[index]}
              </p>)}
            </div>
          </details>)}
        </div>
      </div>}
    </div>

}
