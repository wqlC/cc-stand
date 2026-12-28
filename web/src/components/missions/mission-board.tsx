import { useEffect, useRef, useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Button, buttonVariants } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogTitle, DialogTrigger } from "@/components/ui/dialog"
import { OperatorMarkdown } from "@/components/ui/operator-markdown"
import { api } from "@/api/client"
import { useAppStore } from "@/stores/app-store"

interface Input { item_id: string; message_id: string }
interface Row { item_id?: string; message_id: string; group?: string; at_ms?: number }
const states = { open: "进行中", waiting: "已暂停", done: "已完成", stopped: "已停止" }
const runStates = {
  queued: "排队中", running: "执行中", scheduled: "等待复查", waiting: "上次执行未完成", done: "已有结果",
  cancelled: "已取消", interrupted: "已中断，请核对后再运行", failed: "执行失败，请核对程序或模型",
  blocked: "已阻止，请检查工具版本、任务材料以及消息是否在开启独立执行后收到",
}
interface Run { status: keyof typeof runStates; attempt: number; due_ms?: number; summary?: string; reply?: string; skill: string }
interface ReportEntry { at_ms?: number; skill: string; status: keyof typeof runStates | "legacy"; summary?: string }
interface Task { history?: ReportEntry[]; id: string; state: keyof typeof states; title: string; note: string; inputs: Input[]; run?: Run }
const modes = { off: "手动整理", quote: "只按引用补充", semantic: "AI 自动整理" }
type Mode = keyof typeof modes
interface Decision { passive?: boolean; input: Input; task?: string; original?: string; reason: string; called_ms?: number }
interface Board {
  revision: number
  binding: string
  tasks: Task[]
  worker?: { skill: string; follow: boolean; owner?: string; calls?: number[] }
  skills?: { key: string; name: string }[]
  auto?: { wait_until_ms?: number; mode: Mode; decisions?: Decision[]; since_ms: number }
}
type Change =
  | { op: "worker"; skill: string; follow: boolean; takeover: boolean }
  | { op: "run" | "cancel"; task_id: string }
  | { op: "automation"; mode: Mode }
  | { op: "create"; title: string; input: Input }
  | { op: "attach" | "detach"; task_id: string; input: Input }
  | { op: "note"; task_id: string; note: string }
  | { op: "state"; task_id: string; state: Task["state"] }

const field = "w-full min-w-0 max-w-full rounded border border-border bg-surface px-2 py-1"
const action = buttonVariants({ variant: "secondary", size: "sm" })
const link = "cursor-pointer text-primary underline underline-offset-2 hover:opacity-80"
const active = (task: Task) => task.state === "open" || task.state === "waiting"

export function MissionBoard({ subscriptionId, ccId, rows, ruleName }: { ruleName?: string; subscriptionId: string; ccId: string; rows: Row[] }) {
  const [reset, setReset] = useState(0)
  const [settings, setSettings] = useState(false)
  const [savedMode, setSavedMode] = useState(false)
  const [dirtyMode, setDirtyMode] = useState(false)
  const [filter, setFilter] = useState("当前任务")
  const [editing, setEditing] = useState<Board>()
  const path = "/api/missions/assist?" + new URLSearchParams({ subscription_id: subscriptionId, cc_id: ccId })
  const client = useQueryClient()
  const queryKey = ["private-mission-board", path]
  const change = useMutation({
    mutationFn: (body: Change & Pick<Board, "binding" | "revision">) => api.post<Board>(path, body),
    retry: false, gcTime: 0,
    onError: () => setSettings(false),
    onMutate: () => client.cancelQueries({ queryKey }),
    onSuccess: (updated, body) => {
      client.setQueryData(queryKey, updated)
      setEditing(undefined)
      setDirtyMode(false)
      setSavedMode(body.op === "automation")
      if (body.op === "worker") setSettings(false)
      if (body.op === "create" || body.op === "attach") setFilter("当前任务")
    },
  })
  const paused = !!editing || settings || change.isPending || change.isError
  const query = useQuery({
    queryKey, queryFn: () => api.get<Board>(path), retry: false, gcTime: 0,
    refetchOnWindowFocus: false, refetchOnReconnect: false, refetchInterval: paused ? false : 10000,
  })
  const board = editing ?? query.data
  const failed = change.isError || query.isError
  const refresh = <button type="button" className={action} disabled={change.isPending || query.isFetching}
    onClick={async () => {
      setReset(v => v + 1)
      setSettings(false)
      setEditing(undefined)
      if ((await query.refetch()).isSuccess && change.isError) change.reset()
    }}>刷新任务</button>
  if (!board) return query.isError ? <p role="alert">任务读取失败。{refresh}</p> : <p>读取任务…</p>
  const save = (body: Change) => change.mutate({ ...body, binding: board.binding, revision: board.revision })
  const summary = modes[board.auto?.mode ?? "off"] + " · " + (!board.worker?.skill ? "原助手处理" :
    (board.worker.owner ? "按任务独立执行" : "与原助手并行") + " · " + (board.skills?.find(s => s.key === board.worker?.skill)?.name ?? "工具版本不可用"))
  return <div className="min-w-0 space-y-3 break-words">
    <div className="rounded-lg bg-primary/5 p-3">
      <div className="flex items-center justify-between">
        <strong className="text-sm">本群任务</strong>
        <Dialog open={settings && !failed} onOpenChange={next => {
          if (change.isPending) return
          setSettings(next); setDirtyMode(false); setSavedMode(false)
          if (next) setEditing(board)
          else setEditing(undefined)
        }}>
          <DialogTrigger asChild><Button size="sm" variant="secondary" disabled={change.isPending || !!editing && !settings || failed}>任务设置</Button></DialogTrigger>
          <DialogContent className="overflow-y-auto">
            <DialogTitle>任务设置</DialogTitle>
            <DialogDescription>仅对当前群的「{ruleName || "所选 CC"}」生效。整理和执行分别保存，关闭弹框不会撤销已保存的设置。</DialogDescription>
            <fieldset key={board.revision} className="min-w-0 space-y-4 text-sm leading-6" disabled={change.isPending}>
              {savedMode && !dirtyMode && <p role="status" className="text-xs text-primary">整理方式已保存。执行设置未改变。</p>}
              <Automation board={board} save={save} dirty={setDirtyMode} />
              {dirtyMode ? <p>请先保存整理方式，再设置执行工具。</p> : <WorkerSettings board={board} save={save} />}
            </fieldset>
            <Button disabled={change.isPending} variant="secondary" onClick={() => { setSettings(false); setEditing(undefined) }}>关闭设置</Button>
          </DialogContent>
        </Dialog>
      </div>
      <p className="mt-1 break-words text-primary">{summary}{board.worker?.follow && " · 允许复查"}</p>
    </div>
    <div className="flex items-center justify-between gap-2 text-text-muted">
      <span>{editing ? "编辑中，刷新会放弃未保存内容" : "每 10 秒更新"}</span>{refresh}
    </div>
    {change.isPending && <p role="status" className="text-primary">{change.variables.op === "run" ? `正在提交 ${change.variables.task_id} 的执行请求…` : "正在保存…"}</p>}
    {failed && <p role="alert" className="rounded-md bg-destructive-soft p-2 text-destructive">无法确认最新结果，请刷新核对，避免重复提交。仍可筛选查看。</p>}
    <div className="min-w-0"
      onChangeCapture={e => { if (!(e.target instanceof HTMLSelectElement)) setEditing(board) }}>
      <BoardEditor key={board.binding + ":" + board.revision + ":" + reset} board={board} rows={rows} path={path}
        filter={filter} setFilter={setFilter} save={save} locked={failed || change.isPending} />
    </div>
  </div>
}

function Automation({ board, save, dirty }: { dirty: (v: boolean) => void; board: Board; save: (body: Change) => void }) {
  const current = board.auto?.mode ?? "off"
  const [mode, setMode] = useState<Mode>(current)
  return <section className="space-y-2 border-b border-border pb-4">
    <strong>1. 新消息怎么整理？</strong>
    <select aria-label="自动整理方式" className={field} value={mode} onChange={e => { setMode(e.target.value as Mode); dirty(e.target.value !== current) }}>
      {(Object.keys(modes) as Mode[]).map(key => <option key={key} value={key} disabled={key === "off" && !!board.worker?.owner}>{modes[key]}</option>)}
    </select>
    <p className="text-xs leading-5 text-text-secondary">{mode === "off" ? "由你创建任务或补充到已有任务，原助手照常工作。" :
      mode === "quote" ? "只在明确引用已有任务的消息时自动补充。首条消息通常需要你手动创建任务。" :
      "CC 决定关注哪些消息。AI 将新问题建单，把后续消息归入已有任务。只记进展时不会重新执行。业务归属由执行助手核实。每小时最多 12 次，超额自动等待，可能产生费用。"}</p>
    {mode !== "off" && <p className="text-xs">只整理启用后触发该规则的新消息。有冲突时等你确认，关闭页面后仍会运行。</p>}
    {board.worker?.owner && <p>如要改回手动整理，请先在下方关闭自动执行。</p>}
    {current !== mode && <Button size="sm" onClick={() => save({ op: "automation", mode })}>保存整理方式</Button>}
  </section>
}

function Decisions({ board, select }: { board: Board; select: (id: string) => void }) {
  const decisions = board.auto?.decisions ?? []
  const [limit, setLimit] = useState(50)
  const titles = new Map(board.tasks.map(t => [t.id, t.title]))
  const until = board.auto?.wait_until_ms
  const focus = useAppStore(s => s.setFocusedInboxId)
  return <section>
      {until && <p role="status">本小时整理次数已用完，{new Date(until).toLocaleTimeString()} 后自动继续。</p>}
      {decisions.length > 0 && <details>
        <summary className="cursor-pointer">整理记录 · {decisions.length} 条 · {decisions.filter(d => !d.task && !d.passive).length} 条待确认</summary>
        <ol className="max-h-56 overflow-auto">
          {decisions.slice(-limit).reverse().map(d => <li key={d.input.message_id} className="border-t border-border py-1">
            <div className="flex flex-wrap gap-x-2">
              <strong>{d.task ? titles.get(d.task) ?? d.task : d.passive ? "无需处理" : "待确认"}</strong>
              {d.original && d.original !== d.task && <span>原属 {d.original}</span>}
              <span>{d.reason}</span>
              {d.called_ms && <span className="text-text-muted">AI</span>}
            </div>
            <button type="button" className={link + " max-w-full truncate"} onClick={() => focus(d.input.item_id)}>查看原始处理记录</button>
            {!d.task && <button type="button" className={action + " ml-2"} onClick={() => select(d.input.message_id)}>手动处理</button>}
          </li>)}
        </ol>
        {decisions.length > limit && <button type="button" className={action} onClick={() => setLimit(limit + 50)}>查看更早记录</button>}
      </details>}
    </section>
}

function WorkerSettings({ board, save }: { board: Board; save: (body: Change) => void }) {
  const current = board.worker?.skill ?? ""
  const [skill, setSkill] = useState(current)
  const [follow, setFollow] = useState(board.worker?.follow ?? false)
  const owned = !!board.worker?.owner
  const local = !!skill && skill !== "review-v1"
  const [exclusive, setExclusive] = useState(owned)
  const takeover = local || (!!skill && exclusive)
  const needsRouting = takeover && (!board.auto || board.auto.mode === "off")
  const missing = !!skill && !board.skills?.some(s => s.key === skill)
  return <section className="space-y-2 text-xs leading-5">
    <strong className="text-sm">2. 谁来处理新任务？</strong>
    <p className="font-medium">{owned ? "当前按任务独立执行" : current ? "当前与原助手并行" : "当前由原助手处理"}</p>
    {current && current !== "review-v1" && !owned && <p role="alert">旧配置仍可能重复查询，请确认按任务独立执行或关闭自动执行。</p>}
    <select className={field} aria-label="执行工具" value={skill} onChange={e => { setSkill(e.target.value); setFollow(false); setExclusive(owned) }}>
      <option value="">由原助手处理，不自动执行任务</option>
      {missing && <option disabled value={skill}>请重新选择版本</option>}
      {board.skills?.map(s => <option key={s.key} value={s.key}>{s.name}</option>)}
    </select>
    {skill && <>
      <label className="block"><input type="checkbox" checked={takeover} disabled={local} onChange={e => setExclusive(e.target.checked)} /> 按任务独立执行{local && "（业务工具必选）"}</label>
      {takeover ? <>
        <p>原助手不再重复处理这条规则新命中的群消息。无法确定任务或执行失败时，请你手动处理。其他规则和已开始的工作不受影响。</p>
        {needsRouting && <p role="alert">请先在上方选择按引用或 AI 自动整理并保存，再选执行工具。</p>}
      </> : <p>原助手照常工作，任务板另外做只读研判。</p>}
      <p>执行材料包含标题、进展、关联消息和上次摘要。每小时最多执行 12 次，超额等待。</p>
      <p className="text-amber-700 dark:text-amber-300">{skill === "review-v1"
        ? "交给代理模型只读研判，可能产生费用。"
        : "业务工具仅限已授权的只读查询。直接调用 Skill 的结果保存在个人摘要中，不发到群里。可能产生模型费用。"}</p>
      <label className="block"><input type="checkbox" checked={follow} onChange={e => setFollow(e.target.checked)} /> 允许按需复查</label>
      <p className="text-xs">只有工具请求时才会在 15 分钟后再查，最多复查 2 次。已有结论就停止。</p>
    </>}
    <div className="rounded-lg bg-primary/5 p-3 text-xs leading-5">
      <strong>保存后的效果</strong>
      <p>{skill ? (takeover ? "按任务独立执行" : "原助手照常处理，另做只读分析") + " · " +
        (board.skills?.find(s => s.key === skill)?.name ?? "请重选工具") + (follow ? " · 可按需复查" : " · 不复查") : "原助手处理新消息，任务不会自动运行。"}</p>
      <p>任务报告仅自己可见。把报告回复到群里，需要你提交审批并批准。原助手的回复仍按 CC 策略处理。</p>
    </div>
    {(skill !== current || follow !== !!board.worker?.follow || takeover !== owned) && <>
      {current && <p>保存将取消未完成的执行和复查。</p>}
      {owned && !takeover && <p>保存后，原助手恢复处理新消息，不会重复处理旧消息。</p>}
      <Button size="sm" type="button" disabled={missing || needsRouting} onClick={() => save({ op: "worker", skill, follow, takeover })}>
        {takeover ? "确认按任务独立执行" : skill ? "确认自动执行" : "关闭自动执行"}
      </Button>
    </>}
  </section>
}

function Report({ text }: { text: string }) {
  const [expanded, setExpanded] = useState(false)
  const long = text.length > 160 || text.split("\n").length > 5
  return <>
    <div className={long && !expanded ? "max-h-40 overflow-y-auto" : undefined}>
      <OperatorMarkdown text={text} />
    </div>
    {long && <button type="button" className={link} aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
      {expanded ? "收起报告" : "查看完整排查报告"}
    </button>}
  </>
}

function TaskHistory({ history }: { history: ReportEntry[] }) {
  const [open, setOpen] = useState(false)
  return <details className="border-t border-border pt-2" onToggle={e => setOpen(e.currentTarget.open)}>
    <summary className="cursor-pointer font-medium">排查历史（{history.length}）</summary>
    {open && <ol className="mt-2 space-y-2">
      {history.slice().reverse().map((entry, i) => (
        <li key={history.length - i}>
          <details className="rounded-md bg-surface-muted p-2" open={i === 0}>
            <summary className="cursor-pointer">
              {entry.at_ms ? new Date(entry.at_ms).toLocaleString() : "升级前保留的报告"}
              {" · "}{entry.status === "legacy" ? "时间未知" : entry.status === "scheduled" ? "已申请复查" : entry.status === "waiting" ? "当时已暂停" : runStates[entry.status]}
            </summary>
            <p className="mt-1 text-text-muted">{entry.skill === "review-v1" ? "只读研判" : entry.skill.split("@")[0]} · 仅自己可见</p>
            {entry.summary && <OperatorMarkdown text={entry.summary} />}
          </details>
        </li>
      ))}
    </ol>}
  </details>
}

function TaskResult({ task, board, save, path }: { task: Task; board: Board; save: (body: Change) => void; path: string }) {
  const run = task.run
  const focus = useAppStore(s => s.setFocusedInboxId)
  const report = useMutation({
    mutationFn: () => api.post<{ item_id: string }>(path, {
      op: "report", binding: board.binding, revision: board.revision, task_id: task.id,
    }),
    retry: false, gcTime: 0,
    onSuccess: data => focus(data.item_id),
  })
  const busy = run && ["running", "scheduled", "queued"].includes(run.status)
  const paused = task.state === "waiting"
  const currentReport = run && ["done", "waiting", "scheduled"].includes(run.status) ? run.summary : undefined
  if (!run && !paused && !(active(task) && board.worker?.skill)) return null
  return <section className="my-2 min-w-0 space-y-2">
    {run && <>
      {currentReport ? <div className="flex justify-between gap-2">
        <strong>最近排查结果</strong><span className="text-text-muted">仅自己可见</span>
      </div> : <p className="text-text-secondary">{runStates[run.status]}</p>}
      {run.status === "scheduled" && run.due_ms && <p>下次复查 {new Date(run.due_ms).toLocaleString()}</p>}
      {currentReport && <Report text={currentReport} />}
      {run.reply && ["done", "waiting"].includes(run.status) && task.state !== "stopped" && <>
        <p className="whitespace-pre-wrap break-all">候选群回复 · {run.reply}</p>
        {report.data ? <button type="button" className={link} onClick={() => focus(report.data.item_id)}>查看审批记录</button>
          : <button type="button" className={action} disabled={report.isPending} onClick={() => report.mutate()}>提交回复审批</button>}
        {report.isError && <p role="alert">请核对审批记录、原群扩展发送授权与任务版本。</p>}
      </>}
    </>}
    {!currentReport && !!task.history?.length && <p className="text-text-secondary">上次记录可在下方「排查历史」查看。</p>}
    {paused && <p className="text-text-secondary">不会定时重试。{board.worker?.skill && task.inputs.length
      ? "有新消息需要继续处理时会自动执行，也可以手动执行。"
      : "可添加相关消息，或手动标记为进行中。"}</p>}
    {active(task) && board.worker?.skill && <Button variant={busy ? "destructive" : "default"} className="mt-2 w-full" disabled={!busy && !task.inputs.length}
      onClick={() => save({ op: busy ? "cancel" : "run", task_id: task.id })}>{busy ? "取消执行" : run?.attempt || task.history?.length ? "重新执行" : "立即执行"}</Button>}
  </section>
}

function BoardEditor({ board, rows, save, path, filter, setFilter, locked }: { locked: boolean; filter: string; setFilter: (v: string) => void; board: Board; rows: Row[]; save: (body: Change) => void; path: string }) {
  const focus = useAppStore(s => s.setFocusedInboxId)
  const [message, setMessage] = useState("")
  const [target, setTarget] = useState("")
  const [title, setTitle] = useState("")
  const [missing, setMissing] = useState(false)
  const [limit, setLimit] = useState(50)
  const filters = ["当前任务", "历史任务", ...Object.values(states)]
  const matches = (t: Task, f: string) => f === "当前任务" ? active(t) : f === "历史任务" ? !active(t) : f === states[t.state]
  const tasks = board.tasks.filter(t => matches(t, filter)).reverse()
  const progress = new Map<string, Decision[]>()
  for (const d of board.auto?.decisions ?? []) {
    if (d.passive && d.task) {
      if (!progress.has(d.task)) progress.set(d.task, [])
      progress.get(d.task)?.push(d)
    }
  }
  const decisions = new Map(board.auto?.decisions?.map(d => [d.input.message_id, d]))
  const byID = new Map(rows.map(row => [row.message_id, row]))
  const used = new Set(board.tasks.flatMap(t => t.inputs.map(i => i.message_id)))
  const available = rows.filter(r => r.item_id && !used.has(r.message_id)).reverse()
  const selected = available.find(r => r.message_id === message)
  const input = selected?.item_id ? { item_id: selected.item_id, message_id: message } : null
  return (
    <div className="space-y-2">
      <Decisions board={board} select={id => {
        setMissing(!available.some(r => r.message_id === id))
        setMessage(id)
        setTarget("")
        setTitle("")
      }} />
      <fieldset disabled={locked} className="min-w-0 space-y-2">
        {missing && !selected && <p>这条消息已归入任务或不再可用。</p>}
        {available.length ? <>
          <select className={field} aria-label="待整理消息" value={selected?.message_id ?? ""} onChange={e => setMessage(e.target.value)}>
            <option value="">选择待整理消息（可手动创建或补充）</option>
            {available.map((r, index) => <option key={r.message_id} value={r.message_id}>{r.at_ms ? new Date(r.at_ms).toLocaleString() : ""} {r.group} · 消息 {index + 1}</option>)}
          </select>
          {input && <>
            <button type="button" className={link} onClick={() => focus(input.item_id)}>核对所选消息</button>
            <select className={field} aria-label="目标任务" value={target} onChange={e => setTarget(e.target.value)}>
              <option value="">新建任务</option>
              {board.tasks.filter(active).map(t => <option key={t.id} value={t.id}>{t.id} · {t.title}</option>)}
            </select>
            {!target && <input className={field} placeholder="任务名称，如计划 1001 无曝光" aria-label="任务名称" maxLength={80} value={title} onChange={e => setTitle(e.target.value)} />}
            <button type="button" className={action} disabled={!target && !title.trim()} onClick={() => save(target
              ? { op: "attach", task_id: target, input }
              : { op: "create", title: title.trim(), input })}>{target ? "添加到已有任务" : "创建任务"}</button>
          </>}
        </> : null}
      </fieldset>
      <div role="group" className="grid grid-cols-[repeat(auto-fit,minmax(5.75rem,1fr))] gap-1.5 py-1" aria-label="按状态筛选">
        {filters.map(f => <Button size="sm" variant={filter === f ? "default" : "secondary"} aria-pressed={filter === f} key={f} onClick={() => { setFilter(f); setLimit(50) }}
          className="h-8 px-1 tabular-nums focus-visible:ring-2 focus-visible:ring-primary">
          {f} {board.tasks.filter(t => matches(t, f)).length}
        </Button>)}
      </div>
      <fieldset className="min-w-0 space-y-2" disabled={locked}>
        {!tasks.length && <p className="rounded-lg border border-dashed border-border p-4 text-text-muted">
          {board.tasks.length ? "该状态下暂无任务" : available.length ? "还没有任务。从上方选择一条消息创建任务。" : "暂无任务。触发本规则的新消息可在这里整理，点击「任务设置」选择自动整理方式。"}
        </p>}
        {tasks.slice(0, limit).map(t => (
          <details key={t.id} className="group/card space-y-2 rounded-lg border border-border p-3">
            <summary className="cursor-pointer break-words">
              <span className="text-sm font-semibold">{t.title}</span>
              <span className="mt-1 block text-text-secondary">{t.id} · {states[t.state]} · {t.inputs.length + (progress.get(t.id)?.length ?? 0)} 条消息{t.state === "open" && t.run && " · " + runStates[t.run.status]}</span>
              {t.state === "waiting" && <span className="mt-1 block text-amber-700 dark:text-amber-400 group-open/card:hidden">不会定时重试 · 展开查看详情</span>}
            </summary>
            <TaskResult task={t} board={board} save={save} path={path} />
            {active(t) ? <div className="flex flex-wrap items-start gap-2">
              <Button size="sm" variant="secondary" onClick={() => save({ op: "state", task_id: t.id, state: "done" })}>标记完成</Button>
              <details className="min-w-0 flex-1 open:basis-full">
                <summary className={action}>更多操作</summary>
                <div className="mt-2 space-y-2 rounded-md bg-surface-muted p-2">
                  <strong>补充排查信息</strong>
                  <TaskNote task={t} save={save} board={board} path={path} />
                  <div className="flex flex-wrap gap-2 border-t border-border pt-2">
                    <Button size="sm" variant="secondary" onClick={() => save({ op: "state", task_id: t.id, state: t.state === "waiting" ? "open" : "waiting" })}>
                      {t.state === "waiting" ? "标记为进行中" : "暂停任务"}
                    </Button>
                    <Button size="sm" variant="destructive" onClick={() => save({ op: "state", task_id: t.id, state: "stopped" })}>停止跟踪</Button>
                  </div>
                </div>
              </details>
            </div> : <>
              {t.note && <p className="whitespace-pre-wrap break-words">{t.note}</p>}
              <Button size="sm" variant="secondary" onClick={() => save({ op: "state", task_id: t.id, state: "open" })}>重新打开任务</Button>
            </>}
            <details className="border-t border-border pt-2">
              <summary className="cursor-pointer font-medium">关联消息（{t.inputs.length + (progress.get(t.id)?.length ?? 0)}）</summary>
              {progress.get(t.id)?.map(d => <div className="text-text-muted" key={d.input.message_id}>
                {d.reason} <button type="button" className={link} onClick={() => focus(d.input.item_id)}>查看进展原文</button>
              </div>)}
              <ol className="mt-2 space-y-2 border-l border-border pl-2">
                {t.inputs.map((i, index) => {
                  const at = byID.get(i.message_id)?.at_ms
                  const decision = decisions.get(i.message_id)
                  return <li key={i.message_id}>
                    <div className="flex justify-between gap-2">
                      <button type="button" className={link} onClick={() => focus(i.item_id)}>
                        {index ? "补充消息" : "最初消息"} {at ? new Date(at).toLocaleString() : index + 1} · 查看原记录
                      </button>
                      {active(t) && <button type="button" className={action + " shrink-0"} onClick={() => save({ op: "detach", task_id: t.id, input: i })}>移出任务</button>}
                    </div>
                    {decision && <p className="text-text-muted">{decision.called_ms ? "AI 判断记录" : "整理依据"} · {decision.reason}</p>}
                  </li>
                })}
              </ol>
            </details>
            {!!t.history?.length && <TaskHistory history={t.history} />}
          </details>
        ))}
        {tasks.length > limit && <button type="button" className={action} onClick={() => setLimit(limit + 50)}>查看更多任务</button>}
      </fieldset>
    </div>
  )
}

function TaskNote({ task, save, board, path }: { task: Task; save: (body: Change) => void; board: Board; path: string }) {
  const [note, setNote] = useState(task.note)
  const [confirm, setConfirm] = useState(false)
  const [busy, setBusy] = useState(false)
  const [summary, setSummary] = useState("")
  const [error, setError] = useState("")
  const current = useRef<AbortController | null>(null)
  useEffect(() => () => current.current?.abort(), [])
  async function analyze() {
    if (current.current) return
    const controller = new AbortController()
    current.current = controller
    setBusy(true)
    setConfirm(false)
    setError("")
    setSummary("")
    try {
      const result = await api.post<{ summary: string }>(path.replace("/assist?", "/assist/analyze?"), {
        binding: board.binding, revision: board.revision, task_id: task.id,
      }, controller.signal)
      if (!controller.signal.aborted) setSummary(result.summary)
    } catch {
      setError(controller.signal.aborted ? "已取消本次分析" : "未取得结果，请核对任务版本、输入是否可用及模型是否支持无工具会话。")
    } finally {
      current.current = null
      setBusy(false)
    }
  }
  return <>
    <textarea className={field} aria-label="任务进展" placeholder="写下已核实的信息和下一步建议" maxLength={1000} value={note} onChange={e => { setNote(e.target.value); setConfirm(false) }} />
    <button type="button" className={action} disabled={note === task.note} onClick={() => save({ op: "note", task_id: task.id, note })}>保存进展</button>
    {note !== task.note && <p>保存后保留历史报告，更新的信息会用于下次排查。</p>}
    <div className="my-1 rounded bg-surface p-1">
      {busy ? <button type="button" className={action} onClick={() => current.current?.abort()}>取消分析</button>
        : confirm ? <>
          <p>将本任务标题、已保存进展和 {task.inputs.length} 条消息正文交给当前 CC 的代理模型，可能产生费用。仅整理材料，不查业务系统。</p>
          <button type="button" className={action} onClick={analyze}>确认分析</button>
          <button type="button" className={action + " ml-2"} onClick={() => setConfirm(false)}>取消</button>
        </> : <button type="button" className={action} disabled={note !== task.note || !task.inputs.length || task.inputs.length > 30} onClick={() => setConfirm(true)}>只读分析</button>}
      {error && <p role="alert">{error}</p>}
      {summary && <>
        <p>模型建议（未保存）</p><OperatorMarkdown text={summary} />
        <button type="button" className={action} onClick={() => setNote(summary)}>替换编辑框内容</button>
      </>}
    </div>
  </>
}
