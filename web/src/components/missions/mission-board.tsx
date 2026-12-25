import { useEffect, useRef, useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { api } from "@/api/client"
import { useAppStore } from "@/stores/app-store"

interface Input { item_id: string; message_id: string }
interface Row { item_id?: string; message_id: string; group?: string; at_ms?: number }
const states = { open: "进行中", waiting: "等待补充", done: "已完成", stopped: "已停止" }
interface Task { id: string; state: keyof typeof states; title: string; note: string; inputs: Input[] }
interface Board { revision: number; binding: string; tasks: Task[] }
type Change =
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
      <summary className="cursor-pointer font-medium text-primary">手动归单 · 个人任务</summary>
      {open && <>
        <p className="my-1 text-text-muted">归单只在本机记录。仅确认分析时调用模型，不发群消息，不改变原助手的运行状态。</p>
        {change.isError || query.isError ? (
          <div role="alert">无法确认最新结果，请刷新核对归属和任务状态。
            <button type="button" className={action} onClick={() => { change.reset(); void query.refetch() }}>刷新任务</button>
          </div>
        ) : query.isFetching || !board ? <p>读取任务…</p> : (
          <fieldset disabled={change.isPending}>
            <BoardEditor key={board.binding + ":" + board.revision} board={board} rows={rows} path={path}
              save={body => change.mutate({ ...body, binding: board.binding, revision: board.revision })} />
          </fieldset>
        )}
      </>}
    </details>
  )
}

function BoardEditor({ board, rows, save, path }: { board: Board; rows: Row[]; save: (body: Change) => void; path: string }) {
  const focus = useAppStore(s => s.setFocusedInboxId)
  const [message, setMessage] = useState("")
  const [target, setTarget] = useState("")
  const [title, setTitle] = useState("")
  const used = new Set(board.tasks.flatMap(t => t.inputs.map(i => i.message_id)))
  const available = rows.filter(r => r.item_id && !used.has(r.message_id)).reverse()
  const selected = available.find(r => r.message_id === message)
  const input = selected?.item_id ? { item_id: selected.item_id, message_id: message } : null
  return (
    <div className="space-y-2">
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
            <summary className="cursor-pointer break-all">{t.id} · {t.title} · {states[t.state]} · {t.inputs.length} 条</summary>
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
