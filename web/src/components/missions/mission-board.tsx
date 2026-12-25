import { useEffect, useRef, useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { api } from "@/api/client"
import { useAppStore } from "@/stores/app-store"

interface Input { item_id: string; message_id: string }
interface Row { item_id?: string; message_id: string; group?: string; at_ms?: number }
const states = { open: "进行中", waiting: "等待补充", done: "已完成", stopped: "已停止" }
const runStates = {
  queued: "排队中", running: "执行中", scheduled: "等待复查", waiting: "等待补充", done: "已有结果",
  cancelled: "已取消", interrupted: "已中断，请核对后再运行", failed: "执行失败，请核对程序或模型",
  blocked: "已阻止，请检查最新消息是否由本次接管、Skill 版本和任务材料",
}
interface Run { status: keyof typeof runStates; attempt: number; due_ms?: number; summary?: string; reply?: string; skill: string }
interface Task { id: string; state: keyof typeof states; title: string; note: string; inputs: Input[]; run?: Run }
const modes = { off: "关闭", quote: "仅可信引用", semantic: "引用优先 + AI 语义" }
type Mode = keyof typeof modes
interface Decision { input: Input; task?: string; original?: string; reason: string; called_ms?: number }
interface Board {
  revision: number
  binding: string
  tasks: Task[]
  worker?: { skill: string; follow: boolean; owner?: string; calls?: number[] }
  skills?: { key: string; name: string }[]
  auto?: { mode: Mode; decisions?: Decision[]; since_ms: number }
}
type Change =
  | { op: "worker"; skill: string; follow: boolean; takeover: boolean }
  | { op: "run" | "cancel"; task_id: string }
  | { op: "automation"; mode: Mode }
  | { op: "create"; title: string; input: Input }
  | { op: "attach" | "detach"; task_id: string; input: Input }
  | { op: "note"; task_id: string; note: string }
  | { op: "state"; task_id: string; state: Task["state"] }

const field = "w-full rounded border border-border bg-surface px-2 py-1"
const action = "text-primary hover:underline disabled:opacity-50"
const active = (task: Task) => task.state === "open" || task.state === "waiting"

export function MissionBoard({ subscriptionId, ccId, rows }: { subscriptionId: string; ccId: string; rows: Row[] }) {
  const [open, setOpen] = useState(false)
  const path = "/api/missions/assist?" + new URLSearchParams({ subscription_id: subscriptionId, cc_id: ccId })
  const client = useQueryClient()
  const queryKey = ["private-mission-board", path]
  const query = useQuery({
    queryKey, queryFn: () => api.get<Board>(path), enabled: open, retry: false, gcTime: 0,
    refetchOnWindowFocus: false, refetchOnReconnect: false,
  })
  const change = useMutation({
    mutationFn: (body: Change & Pick<Board, "binding" | "revision">) => api.post<Board>(path, body),
    retry: false, gcTime: 0,
    onSuccess: (updated) => client.setQueryData(queryKey, updated),
  })
  const board = query.data
  return (
    <details className="rounded border border-border p-2" onToggle={e => setOpen(e.currentTarget.open)}>
      <summary className="cursor-pointer font-medium text-primary">个人任务 · 归单设置</summary>
      {open && <>
        <p className="my-1 text-text-muted">归单不发群消息。请先保存编辑，再刷新查看后台结果。</p>
        {change.isError || query.isError ? (
          <div role="alert">无法确认最新结果，请刷新核对归属和任务状态。
            <button type="button" className={action} onClick={() => { change.reset(); void query.refetch() }}>刷新任务</button>
          </div>
        ) : query.isFetching || !board ? <p>读取任务…</p> : (
          <fieldset disabled={change.isPending}>
            <button type="button" className={action} onClick={() => void query.refetch()}>刷新任务</button>
            <BoardEditor key={board.binding + ":" + board.revision} board={board} rows={rows} path={path}
              save={body => change.mutate({ ...body, binding: board.binding, revision: board.revision })} />
          </fieldset>
        )}
      </>}
    </details>
  )
}

function Automation({ board, save, select }: { board: Board; save: (body: Change) => void; select: (id: string) => void }) {
  const current = board.auto?.mode ?? "off"
  const [mode, setMode] = useState<Mode>(current)
  const decisions = board.auto?.decisions ?? []
  const focus = useAppStore(s => s.setFocusedInboxId)
  return (
    <section className="my-2 space-y-1 border-y border-border py-2">
      <strong>自动归单 · {modes[current]}</strong>
      <select aria-label="自动归单策略" className={field} value={mode} onChange={e => setMode(e.target.value as Mode)}>
        {(Object.keys(modes) as Mode[]).map(key => <option value={key} key={key} disabled={key === "off" && !!board.worker?.owner}>{modes[key]}</option>)}
      </select>
      {board.worker?.owner && <p>任务接管中。要关闭自动归单，请先关闭自动执行。</p>}
      {mode !== "off" && <p>仅处理本 CC 启用后新触发的消息，关闭页面仍运行。可信引用直接关联，冲突留待确认。</p>}
      {mode === "semantic" && <p className="text-amber-700 dark:text-amber-300">
        无引用时可能将新消息和最多 3 个任务的标题及首条消息发给代理模型，自动建单或补充。每小时最多 12 次，可能产生费用。
      </p>}
      {current !== mode && <button type="button" className={action} onClick={() => save({ op: "automation", mode })}>
        {mode === "off" ? "确认关闭" : "确认启用" + modes[mode]}
      </button>}
      {decisions.length >= 1000 && <p role="alert">已达自动判断记录上限，请改用手动归单。</p>}
      {decisions.length > 0 && <details>
        <summary className="cursor-pointer">归单记录 · {decisions.length} 条</summary>
        <ol className="max-h-56 overflow-auto">
          {decisions.slice().reverse().map(d => <li key={d.input.message_id} className="border-t border-border py-1">
            <div className="flex flex-wrap gap-x-2">
              <strong>{d.task ?? "待确认"}</strong>
              {d.original && d.original !== d.task && <span>原属 {d.original}</span>}
              <span>{d.reason}</span>
              {d.called_ms && <span className="text-text-muted">AI</span>}
            </div>
            <button type="button" className={action + " max-w-full truncate"} onClick={() => focus(d.input.item_id)}>{d.input.message_id}</button>
            {!d.task && <button type="button" className={action + " ml-2"} onClick={() => select(d.input.message_id)}>手动处理</button>}
          </li>)}
        </ol>
      </details>}
    </section>
  )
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
  return <section className="space-y-1 border-b border-border pb-2">
    <strong>自动执行 Skill · {board.skills?.find(s => s.key === current)?.name ?? (current ? "版本不可用" : "关闭")}</strong>
    <p className="font-medium">{owned ? "当前由任务接管" : current ? "当前与原助手并行" : "当前由原助手处理"}</p>
    {current && current !== "review-v1" && !owned && <p role="alert">旧配置仍可能重复查询，请确认任务接管或关闭自动执行。</p>}
    <select className={field} aria-label="自动执行 Skill" value={skill} onChange={e => { setSkill(e.target.value); setFollow(false); setExclusive(owned) }}>
      <option value="">关闭</option>
      {missing && <option disabled value={skill}>请重新选择版本</option>}
      {board.skills?.map(s => <option key={s.key} value={s.key}>{s.name}</option>)}
    </select>
    {skill && <>
      <label className="block"><input type="checkbox" checked={takeover} disabled={local} onChange={e => setExclusive(e.target.checked)} /> 任务接管{local && "（业务 Skill 必选）"}</label>
      {takeover ? <>
        <p>本 CC 新命中的群消息只交给任务板，原助手不再处理这些消息。其他 CC 和已开始的工作不受影响。归单不确定或执行失败时请人工核对。</p>
        {needsRouting && <p role="alert">请先在上方启用并保存自动归单，再选择 Skill。</p>}
        {board.auto?.mode === "quote" && <p>仅可信引用模式下，首条消息通常需要手动建单。</p>}
      </> : <p>原助手照常工作，任务板另外做只读研判。</p>}
      <p>执行材料包含标题、进展、关联消息和上次摘要。每小时最多执行 12 次，超额等待。</p>
      <p className="text-amber-700 dark:text-amber-300">{skill === "review-v1"
        ? "交给代理模型只读研判，可能产生费用。"
        : "本机程序拥有当前账号权限，仅启用已审查的只读程序。"}</p>
      <label className="block"><input type="checkbox" checked={follow} onChange={e => setFollow(e.target.checked)} /> 允许 Skill 请求每隔 15 分钟复查，最多两次</label>
    </>}
    {(skill !== current || follow !== !!board.worker?.follow || takeover !== owned) && <>
      {current && <p>保存将取消未完成的执行和复查。</p>}
      {owned && !takeover && <p>保存后，原助手恢复处理新消息，已接管的消息不会自动重放。</p>}
      <button type="button" disabled={missing || needsRouting} className={action} onClick={() => save({ op: "worker", skill, follow, takeover })}>
        {takeover ? "确认任务接管" : skill ? "确认自动执行" : "关闭自动执行"}
      </button>
    </>}
  </section>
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
  if (!run && !board.worker?.skill) return null
  return <section className="my-2 space-y-1 rounded border border-border p-2">
    {run && <>
      <strong>{run.skill === "review-v1" ? "只读研判" : run.skill.split("@")[0]} · {runStates[run.status]}</strong>
      {run.status === "scheduled" && run.due_ms && <p>下次复查 {new Date(run.due_ms).toLocaleString()}</p>}
      {run.summary && <p className="whitespace-pre-wrap break-all">个人摘要（仅自己可见） · {run.summary}</p>}
      {run.reply && ["done", "waiting"].includes(run.status) && task.state !== "stopped" && <>
        <p className="whitespace-pre-wrap break-all">候选群回复 · {run.reply}</p>
        {report.data ? <button type="button" className={action} onClick={() => focus(report.data.item_id)}>查看审批记录</button>
          : <button type="button" className={action} disabled={report.isPending} onClick={() => report.mutate()}>提交原群审批</button>}
        {report.isError && <p role="alert">请核对审批记录、原群扩展发送授权与任务版本。</p>}
      </>}
    </>}
    {active(task) && board.worker?.skill && <button type="button" className={action + " block"} disabled={!busy && !task.inputs.length}
      onClick={() => save({ op: busy ? "cancel" : "run", task_id: task.id })}>{busy ? "取消执行" : "立即排队"}</button>}
  </section>
}

function BoardEditor({ board, rows, save, path }: { board: Board; rows: Row[]; save: (body: Change) => void; path: string }) {
  const focus = useAppStore(s => s.setFocusedInboxId)
  const [message, setMessage] = useState("")
  const [target, setTarget] = useState("")
  const [title, setTitle] = useState("")
  const [missing, setMissing] = useState(false)
  const used = new Set(board.tasks.flatMap(t => t.inputs.map(i => i.message_id)))
  const available = rows.filter(r => r.item_id && !used.has(r.message_id)).reverse()
  const selected = available.find(r => r.message_id === message)
  const input = selected?.item_id ? { item_id: selected.item_id, message_id: message } : null
  return (
    <div className="space-y-2">
      <Automation board={board} save={save} select={id => {
        setMissing(!available.some(r => r.message_id === id))
        setMessage(id)
        setTarget("")
        setTitle("")
      }} />
      <WorkerSettings board={board} save={save} />
      {missing && !selected && <p>消息已离开当前观察窗口，无法重新归单。</p>}
      {available.length ? <>
        <select className={field} aria-label="待归单消息" value={selected?.message_id ?? ""} onChange={e => setMessage(e.target.value)}>
          <option value="">选择一条未归单的消息</option>
          {available.map(r => <option key={r.message_id} value={r.message_id}>{r.at_ms ? new Date(r.at_ms).toLocaleString() : ""} {r.group} · {r.message_id}</option>)}
        </select>
        {input && <>
          <button type="button" className={action} onClick={() => focus(input.item_id)}>核对原轮次</button>
          <select className={field} aria-label="目标任务" value={target} onChange={e => setTarget(e.target.value)}>
            <option value="">新建任务</option>
            {board.tasks.filter(active).map(t => <option key={t.id} value={t.id}>{t.id} · {t.title}</option>)}
          </select>
          {!target && <input className={field} placeholder="任务名称，如计划 1001 无曝光" aria-label="任务名称" maxLength={80} value={title} onChange={e => setTitle(e.target.value)} />}
          <button type="button" className={action} disabled={!target && !title.trim()} onClick={() => save(target
            ? { op: "attach", task_id: target, input }
            : { op: "create", title: title.trim(), input })}>{target ? "确认补充" : "确认建单"}</button>
        </>}
      </> : <p>当前窗口没有待归单消息</p>}
      <div className="max-h-80 space-y-2 overflow-auto">
        {board.tasks.slice().reverse().map(t => (
          <details key={t.id} className="border-t border-border pt-1">
            <summary className="cursor-pointer break-all">{t.id} · {t.title} · {states[t.state]} · {t.inputs.length} 条{t.run && " · " + runStates[t.run.status]}</summary>
            <TaskResult task={t} board={board} save={save} path={path} />
            {t.inputs.map(i => <div className="flex gap-2" key={i.message_id}>
              <button type="button" className={action + " truncate"} onClick={() => focus(i.item_id)}>{i.message_id}</button>
              {active(t) && <button type="button" className="shrink-0" onClick={() => save({ op: "detach", task_id: t.id, input: i })}>移出任务</button>}
            </div>)}
            {active(t) ? <TaskNote task={t} save={save} board={board} path={path} /> : <p className="whitespace-pre-wrap break-all">{t.note}</p>}
            <div className="flex flex-wrap gap-3">
              {(Object.keys(states) as Task["state"][]).filter(state => state !== t.state && (active(t) || state === "open")).map(state =>
                <button type="button" className={action} key={state} onClick={() => save({ op: "state", task_id: t.id, state })}>
                  {{ open: "恢复", waiting: "等待补充", done: "完成", stopped: "停止记录" }[state]}
                </button>)}
            </div>
          </details>
        ))}
      </div>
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
    <textarea className={field} aria-label="任务进展" placeholder="记录已查内容和下一步" maxLength={1000} value={note} onChange={e => { setNote(e.target.value); setConfirm(false) }} />
    <button type="button" className={action} disabled={note === task.note} onClick={() => save({ op: "note", task_id: task.id, note })}>保存进展</button>
    {note !== task.note && <p>进展未保存，其他更改会丢弃本次编辑。</p>}
    <div className="my-1 rounded bg-surface p-1">
      {busy ? <button type="button" className={action} onClick={() => current.current?.abort()}>取消分析</button>
        : confirm ? <>
          <p>将本任务标题、已保存进展和 {task.inputs.length} 条消息正文交给当前 CC 的代理模型，可能产生费用。仅整理材料，不查业务系统。</p>
          <button type="button" className={action} onClick={analyze}>确认分析</button>
          <button type="button" className="ml-3" onClick={() => setConfirm(false)}>取消</button>
        </> : <button type="button" className={action} disabled={note !== task.note || !task.inputs.length || task.inputs.length > 30} onClick={() => setConfirm(true)}>只读分析</button>}
      {error && <p role="alert">{error}</p>}
      {summary && <>
        <p className="whitespace-pre-wrap break-all">模型建议（未保存） · {summary}</p>
        <button type="button" className={action} onClick={() => setNote(summary)}>替换编辑框内容</button>
      </>}
    </div>
  </>
}
