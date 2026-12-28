import type { ReactNode } from "react"
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { api } from "@/api/client"
import type { InboxItem, MissionRecord } from "@/types/api"
import { MissionDetail, MissionPanelBody } from "./mission-panel"
import { MissionObserver } from "./mission-observer"
import { MissionBoard } from "./mission-board"
import { InternalMessageCard } from "@/components/timeline/internal-message-card"

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, params, search, className }: { children: ReactNode; params: { subscriptionId?: string; standId?: string }; search?: { mission: string }; className: string }) =>
    <a className={className} href={params.standId ? `/stand-chats/${params.standId}` : `/subscriptions/${params.subscriptionId}?mission=${search?.mission}`}>{children}</a>,
}))

const record: MissionRecord = {
  id: "mission-a", origin_subscription_id: "a", participants: ["a", "b", "c", "d"],
  goal: "协调发布准备", context: "确认资源、排期和监控。", progress: "资源与排期已确认，等待监控反馈。",
  created_at: "2026-09-08T10:00:00Z", updated_at: "2026-09-08T10:05:00Z",
}
const names = ["分析订阅", "资源订阅", "排期订阅", "监控订阅"]
const subscriptions = record.participants.map((id, i) => ({ id, name: names[i] }))

function renderWithQuery(children: ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity }, mutations: { retry: false } } })
  return { client, ...render(<QueryClientProvider client={client}>{children}</QueryClientProvider>) }
}

beforeEach(() => {
  vi.spyOn(api, "get").mockImplementation(async (path) => {
    if (path === "/api/subscriptions") return subscriptions
    if (path === "/api/stands") return { stands: [{ id: "reviewer", name: "评审", path: "review", parent_id: "root", cc_count: 1 }] }
    if (path.startsWith("/api/missions?")) return { records: [record] }
    if (path.startsWith("/api/missions/mission-a?")) return {
      record,
      messages: [{ id: "message-bd", from: "b", to: "d", content: "请补充监控情况。", created_at: record.updated_at, status: "ignored" }],
    }
    throw new Error(`Unexpected GET ${path}`)
  })
})
afterEach(() => { cleanup(); vi.restoreAllMocks() })

describe("Mission conversation context", () => {
  it("keeps receipts out of the review count and shows deferred work and history", async () => {
    const input = { item_id: "i", message_id: "m" }
    const task = { id: "T1", title: "当前告警", inputs: [input], state: "open", note: "" }
    vi.mocked(api.get).mockResolvedValue({ binding: "v1", revision: 2,
      tasks: [task, { ...task, id: "T2", title: "之前的告警", state: "done" }],
      auto: { mode: "semantic", wait_until_ms: Date.now() + 60000, decisions: [
        { input, passive: true, reason: "已忽略" },
        { input: { item_id: "i2", message_id: "m2" }, passive: true, task: "T1", reason: "仅记录 · 收到结论" },
      ] },
    })
    renderWithQuery(<MissionBoard subscriptionId="b" ccId="cc-1" rows={[]} />)
    expect(await screen.findByText(/后自动继续/)).toBeVisible()
    expect(screen.getByText(/0 条待确认/)).toBeVisible()
    expect(screen.queryByText("之前的告警")).toBeNull()
    fireEvent.click(screen.getByText(/T1 · 进行中/))
    expect(screen.getByText("查看进展原文")).not.toBeVisible()
    fireEvent.click(screen.getByText("关联消息（2）"))
    expect(screen.getByText("查看进展原文")).toBeVisible()
    fireEvent.click(screen.getByText("历史任务 1"))
    expect(screen.getByText("之前的告警")).toBeVisible()
  })

  it("keeps pending edits across refreshes and filters by task state", async () => {
    const task = { id: "T01", title: "曝光", state: "open", note: "", inputs: [] }
    const board = { binding: "b", revision: 3, tasks: [task, { ...task, id: "T02", title: "点击", state: "done" }] }
    vi.mocked(api.get).mockResolvedValue(board)
    const post = vi.spyOn(api, "post")
    const { client } = renderWithQuery(<MissionBoard subscriptionId="b" ccId="cc-1" rows={[]} />)
    fireEvent.click(await screen.findByText("进行中 1"))
    expect(screen.queryByText("点击")).toBeNull()
    fireEvent.click(screen.getByText("曝光"))
    fireEvent.click(screen.getByText("更多操作"))
    fireEvent.change(screen.getByLabelText("任务进展"), { target: { value: "保留草稿" } })
    client.setQueryData(["private-mission-board", "/api/missions/assist?subscription_id=b&cc_id=cc-1"], { ...board, revision: 4 })
    await screen.findByText(/编辑中/)
    expect(screen.getByLabelText("任务进展")).toHaveValue("保留草稿")
    expect(post).not.toHaveBeenCalled()
  })

  it("defaults to the main rule, scopes cross-group links and never writes on cancel", async () => {
    const post = vi.spyOn(api, "post")
    const read = vi.mocked(api.get).mockImplementation(async path => {
      if (path === "/api/subscriptions") return [{ name: "群乙", id: "b", source: { type: "group" } }]
      if (path === "/api/stands") return { stands: [] }
      if (path.startsWith("/api/cc?")) return { cc: ["extra", "main"].map(id => ({
        id, stand_id: "a", source: { ref: "b" }, state: "active", takeover: id === "main",
      })) }
      if (path.startsWith("/api/missions/observe")) return { suggestions: [] }
      return { binding: "v", revision: 0, tasks: [] }
    })
    renderWithQuery(<MissionObserver subscriptionId="b" />)
    fireEvent.click(await screen.findByText("任务设置"))
    expect(read).not.toHaveBeenCalledWith("/api/missions/assist?subscription_id=b&cc_id=extra")
    fireEvent.change(screen.getByLabelText("自动整理方式"), { target: { value: "semantic" } })
    fireEvent.click(screen.getByText("关闭设置"))
    expect(screen.getByText("手动整理 · 原助手处理")).toBeVisible()
    fireEvent.click(screen.getByText("跨群查看"))
    const links = await screen.findAllByRole("link")
    expect(links[0]).toHaveAttribute("href", "/subscriptions/b?side=tasks&taskCC=extra")
    expect(post).not.toHaveBeenCalled()
  })

  it("only enables automatic grouping after confirmation and supports review and disabling", async () => {
    const input = { item_id: "ix", message_id: "x" }
    const board = { binding: "b1", revision: 0, tasks: [] }
    vi.mocked(api.get).mockResolvedValue(board)
    const post = vi.spyOn(api, "post")
      .mockResolvedValueOnce({ ...board, revision: 2, auto: { mode: "semantic", decisions: [{ input, reason: "引用与任务冲突" }] } })
      .mockResolvedValueOnce({ ...board, revision: 3, auto: { mode: "off" } })
    renderWithQuery(<MissionBoard subscriptionId="b" ccId="cc-1" rows={[input]} />)
    fireEvent.click(await screen.findByText("任务设置"))
    const mode = await screen.findByLabelText("自动整理方式")
    expect(mode).toHaveValue("off")
    fireEvent.change(mode, { target: { value: "semantic" } })
    expect(screen.getByText(/每小时最多 12 次/)).toBeVisible()
    expect(screen.getByText(/CC 决定关注哪些消息/)).toHaveTextContent("业务归属由执行助手核实")
    expect(post).not.toHaveBeenCalled()
    fireEvent.click(screen.getByText("保存整理方式"))
    await screen.findByText("当前由原助手处理")
    fireEvent.click(screen.getByText("关闭设置"))
    fireEvent.click(await screen.findByText(/整理记录/))
    expect(screen.getByText("引用与任务冲突")).toBeVisible()
    fireEvent.click(screen.getByText("手动处理"))
    expect(screen.getByLabelText("待整理消息")).toHaveValue("x")
    fireEvent.click(screen.getByText("任务设置"))
    fireEvent.change(screen.getByLabelText("自动整理方式"), { target: { value: "off" } })
    fireEvent.click(screen.getByText("保存整理方式"))
    await screen.findByText("当前由原助手处理")
    fireEvent.click(screen.getByText("关闭设置"))
    expect(await screen.findByText("手动整理 · 原助手处理")).toBeVisible()
    expect(post).toHaveBeenLastCalledWith("/api/missions/assist?subscription_id=b&cc_id=cc-1",
      { op: "automation", mode: "off", binding: "b1", revision: 2 })
  })

  it("requires routing before takeover and restores proxy only after confirmation", async () => {
    const board = { binding: "v1", revision: 2, tasks: [], skills: [{ key: "local@123", name: "local" }] }
    vi.mocked(api.get).mockResolvedValue(board)
    const post = vi.spyOn(api, "post")
      .mockResolvedValueOnce({ ...board, revision: 3, auto: { mode: "quote" } })
      .mockResolvedValueOnce({ ...board, revision: 4, auto: { mode: "quote" }, worker: { skill: "local@123", owner: "gen", follow: false } })
      .mockResolvedValueOnce({ ...board, revision: 5, auto: { mode: "quote" } })
    renderWithQuery(<MissionBoard subscriptionId="b" ccId="cc-1" rows={[]} />)
    fireEvent.click(await screen.findByText("任务设置"))
    fireEvent.change(await screen.findByLabelText("执行工具"), { target: { value: "local@123" } })
    expect(screen.getByText("确认按任务独立执行")).toBeDisabled()
    expect(screen.getByText(/请先在上方/)).toBeVisible()
    expect(post).not.toHaveBeenCalled()
    fireEvent.change(screen.getByLabelText("自动整理方式"), { target: { value: "quote" } })
    fireEvent.click(screen.getByText("保存整理方式"))
    await screen.findByText("当前由原助手处理")
    fireEvent.change(screen.getByLabelText("执行工具"), { target: { value: "local@123" } })
    fireEvent.click(screen.getByText("确认按任务独立执行"))
    await screen.findByText(/只按引用补充 · 按任务独立执行/)
    fireEvent.click(screen.getByText("任务设置"))
    expect(screen.getByText(/首条消息通常/)).toBeVisible()
    fireEvent.change(screen.getByLabelText("执行工具"), { target: { value: "" } })
    expect(screen.getByText(/原助手恢复处理/)).toBeVisible()
    fireEvent.click(screen.getByText("关闭自动执行"))
    await screen.findByText(/只按引用补充 · 原助手处理/)
    expect(post).toHaveBeenLastCalledWith("/api/missions/assist?subscription_id=b&cc_id=cc-1",
      { op: "worker", skill: "", follow: false, takeover: false, binding: "v1", revision: 4 })
  })

  it("keeps filters usable while a rerun is pending and after a failed submission", async () => {
    const worker = { skill: "local@123", follow: false }
    const run = { status: "waiting", attempt: 1, skill: worker.skill }
    const task = { id: "T008", state: "waiting", title: "核实结果", inputs: [{ item_id: "i", message_id: "a" }], note: "", run }
    const tasks = [task, { ...task, id: "T009", title: "跟进任务", state: "open", run: undefined }]
    vi.mocked(api.get).mockResolvedValue({ binding: "v1", revision: 3, tasks, worker })
    let fail!: () => void
    const post = vi.spyOn(api, "post").mockReturnValue(new Promise((_, reject) => {
      fail = () => reject(new Error("conflict"))
    }))
    renderWithQuery(<MissionBoard subscriptionId="b" ccId="cc-1" rows={[]} />)
    fireEvent.click(await screen.findByText("已暂停 1"))
    fireEvent.click(screen.getByText("核实结果"))
    fireEvent.click(screen.getByText("重新执行"))
    await screen.findByText(/正在提交 T008/)
    expect(screen.getByText("重新执行")).toBeDisabled()
    expect(screen.getByText("进行中 1")).toBeEnabled()
    fireEvent.click(screen.getByText("进行中 1"))
    expect(screen.getByText("跟进任务")).toBeVisible()
    fail()
    await screen.findByRole("alert")
    expect(screen.getByText("已暂停 1")).toBeEnabled()
    fireEvent.click(screen.getByText("已暂停 1"))
    expect(screen.getByText("已暂停 1")).toHaveAttribute("aria-pressed", "true")
    expect(screen.getByText("重新执行")).toBeDisabled()
    fireEvent.click(screen.getByText("刷新任务"))
    await waitFor(() => expect(screen.getByText("重新执行")).toBeEnabled())
    expect(post).toHaveBeenCalledTimes(1)
  })

  it("shows a paused task once and separates rerunning from changing its status", async () => {
    const worker = { skill: "local@123", follow: true }
    const run = { status: "waiting", attempt: 1, skill: worker.skill, summary: "查询工具不可用" }
    const task = { id: "T008", state: "waiting", title: "核实结果", inputs: [{ item_id: "i", message_id: "a" }], note: "", run }
    const board = { binding: "v1", revision: 3, tasks: [task], worker }
    vi.mocked(api.get).mockResolvedValue(board)
    const post = vi.spyOn(api, "post").mockResolvedValue({ ...board, revision: 4 })
    renderWithQuery(<MissionBoard subscriptionId="b" ccId="cc-1" rows={[]} />)
    fireEvent.click(await screen.findByText("T008 · 已暂停 · 1 条消息"))
    expect(screen.getByText("查询工具不可用")).toBeVisible()
    expect(screen.getByText(/不会定时重试。/)).toBeVisible()
    expect(screen.getByText("标记完成")).toBeVisible()
    expect(screen.getByText("标记为进行中")).not.toBeVisible()
    fireEvent.click(screen.getByText("更多操作"))
    expect(screen.getByText("标记为进行中")).toBeVisible()
    expect(screen.getByText("停止跟踪")).toBeVisible()
    expect(post).not.toHaveBeenCalled()
    fireEvent.click(screen.getByText("重新执行"))
    await waitFor(() => expect(post).toHaveBeenCalledWith("/api/missions/assist?subscription_id=b&cc_id=cc-1",
      { op: "run", task_id: "T008", binding: "v1", revision: 3 }))
  })

  it("renders safe Markdown and keeps old reports read-only after a rerun", async () => {
    const summary = "**已恢复** [详情](https://example.test/a)\n\n| 项目 | 数量 |\n|---|---|\n|差异|0|\n\n![图](https://example.test/pixel) [危险](javascript:alert)\n\n" + "补充说明".repeat(45)
    const run = { status: "done", skill: "local@1", attempt: 1, summary }
    const history = [{ status: "legacy", skill: run.skill, summary: "**上次结论**" }, { ...run, at_ms: 1234567890123 }]
    const task = { id: "T01", title: "排查", state: "open", note: "", inputs: [], run, history }
    vi.mocked(api.get).mockResolvedValue({ binding: "v1", revision: 1, tasks: [task] })
    const post = vi.spyOn(api, "post")
    const { container } = renderWithQuery(<MissionBoard subscriptionId="b" ccId="cc-1" rows={[]} />)
    fireEvent.click(await screen.findByText("排查"))
    fireEvent.click(screen.getByText("查看完整排查报告"))
    expect(screen.getByText("已恢复").tagName).toBe("STRONG")
    expect(screen.getByRole("table")).toBeVisible()
    expect(screen.getByRole("link", { name: "详情" })).toHaveAttribute("href", "https://example.test/a")
    expect(container.querySelectorAll("img,script,a")).toHaveLength(1)
    expect(screen.queryByText("上次结论")).toBeNull()
    fireEvent.click(screen.getByText("排查历史（2）"))
    fireEvent.click(await screen.findByText(/升级前保留的报告/))
    expect(screen.getByText("上次结论")).toBeVisible()
    expect(screen.queryByText("提交回复审批")).toBeNull()
    expect(post).not.toHaveBeenCalled()
  })

  it("does not present the previous report as the result of a running task", async () => {
    const run = { status: "running", skill: "local@1", attempt: 1, summary: "上一轮的结论" }
    const history = [{ ...run, status: "done", at_ms: 1234567890123 }]
    const task = { id: "T01", title: "复核", state: "open", note: "", inputs: [], run, history }
    vi.mocked(api.get).mockResolvedValue({ binding: "v1", revision: 4, tasks: [task] })
    renderWithQuery(<MissionBoard subscriptionId="b" ccId="cc-1" rows={[]} />)
    fireEvent.click(await screen.findByText("复核"))
    expect(screen.queryByText("上一轮的结论")).toBeNull()
    expect(screen.getByText(/上次记录可在下方/)).toBeVisible()
    fireEvent.click(screen.getByText("排查历史（1）"))
    expect(await screen.findByText("上一轮的结论")).toBeVisible()
  })

  it("opts into a pinned program and requests approval by task key only", async () => {
    const path = "/api/missions/assist?subscription_id=b&cc_id=cc-1"
    const board = { binding: "v1", revision: 2, auto: { mode: "semantic" }, tasks: [], skills: [{ key: "local@123", name: "local" }] }
    vi.mocked(api.get).mockResolvedValue(board)
    const worker = { skill: "local@123", follow: true }
    const run = { status: "done", summary: "合成私密数据", reply: "公开回复", skill: worker.skill }
    const task = { id: "T004", state: "open", title: "任务", inputs: [], note: "", run }
    const post = vi.spyOn(api, "post")
      .mockResolvedValueOnce({ ...board, revision: 3, tasks: [task], worker: { ...worker, owner: "gen" } })
      .mockResolvedValueOnce({ item_id: "draft" })
    renderWithQuery(<MissionBoard subscriptionId="b" ccId="cc-1" rows={[]} />)
    fireEvent.click(await screen.findByText("任务设置"))
    const select = await screen.findByLabelText("执行工具")
    expect(select).toHaveValue("")
    fireEvent.change(select, { target: { value: worker.skill } })
    fireEvent.click(screen.getByLabelText(/允许按需复查/))
    expect(post).not.toHaveBeenCalled()
    expect(screen.getByLabelText(/按任务独立执行（业务/)).toBeChecked()
    fireEvent.click(screen.getByText("确认按任务独立执行"))
    fireEvent.click(await screen.findByText(/T004.*已有结果/))
    expect(post).toHaveBeenCalledWith(path, { op: "worker", ...worker, takeover: true, binding: "v1", revision: 2 })
    expect(screen.getByText("合成私密数据")).toBeVisible()
    expect(screen.getByText(/公开回复/)).toBeVisible()
    fireEvent.click(screen.getByText("提交回复审批"))
    await screen.findByText("查看审批记录")
    expect(post).toHaveBeenLastCalledWith(path, { op: "report", task_id: "T004", binding: "v1", revision: 3 })
    expect(post).toHaveBeenCalledTimes(2)
  })

  it("only submits the task key on confirmation and keeps the model result unsaved", async () => {
    const task = { id: "T003", title: "曝光", state: "open", inputs: [{ item_id: "i", message_id: "a" }], note: "旧进展" }
    vi.mocked(api.get).mockResolvedValue({ binding: "v1", revision: 3, tasks: [task] })
    const post = vi.spyOn(api, "post").mockResolvedValue({ summary: "合成摘要" })
    renderWithQuery(<MissionBoard subscriptionId="b" ccId="cc-1" rows={[]} />)
    fireEvent.click(await screen.findByText(/T003.*进行中/))
    expect(screen.getByText("只读分析")).not.toBeVisible()
    fireEvent.click(screen.getByText("更多操作"))
    fireEvent.click(screen.getByText("只读分析"))
    expect(post).not.toHaveBeenCalled()
    fireEvent.click(screen.getByText("确认分析"))
    expect(await screen.findByText(/合成摘要/)).toBeVisible()
    expect(post).toHaveBeenCalledWith("/api/missions/assist/analyze?subscription_id=b&cc_id=cc-1",
      { binding: "v1", revision: 3, task_id: "T003" }, expect.any(AbortSignal))
    expect(screen.getByLabelText("任务进展")).toHaveValue("旧进展")
    fireEvent.click(screen.getByText("替换编辑框内容"))
    expect(screen.getByLabelText("任务进展")).toHaveValue("合成摘要")
    expect(post).toHaveBeenCalledTimes(1)
  })

  it("requires explicit confirmation and never silently retries a stale change", async () => {
    const path = "/api/missions/assist?subscription_id=b&cc_id=cc-1"
    const board = { binding: "v1", revision: 0, tasks: [] }
    vi.mocked(api.get).mockResolvedValue(board)
    const input = { item_id: "item-a", message_id: "a" }
    const next = { item_id: "item-b", message_id: "b" }
    const task = { id: "T001", title: "曝光", state: "open", inputs: [input], note: "" }
    const post = vi.spyOn(api, "post")
      .mockResolvedValueOnce({ ...board, revision: 1, tasks: [task] })
      .mockResolvedValueOnce({ ...board, revision: 2, tasks: [{ ...task, inputs: [input, next] }] })
      .mockRejectedValueOnce(new Error("conflict"))
    renderWithQuery(<MissionBoard subscriptionId="b" ccId="cc-1" rows={[input, next]} />)
    await waitFor(() => expect(api.get).toHaveBeenCalledWith(path))
    fireEvent.change(await screen.findByLabelText("待整理消息"), { target: { value: "a" } })
    fireEvent.change(screen.getByLabelText("任务名称"), { target: { value: "曝光" } })
    expect(post).not.toHaveBeenCalled()
    fireEvent.click(screen.getByText("创建任务"))
    await screen.findByText(/T001.*进行中.*1 条/)
    expect(post).toHaveBeenCalledWith(path, { binding: "v1", revision: 0, op: "create", title: "曝光", input })
    fireEvent.change(screen.getByLabelText("待整理消息"), { target: { value: "b" } })
    fireEvent.change(screen.getByLabelText("目标任务"), { target: { value: "T001" } })
    fireEvent.click(screen.getByText("添加到已有任务"))
    fireEvent.click(await screen.findByText(/T001.*进行中.*2 条/))
    expect(post).toHaveBeenCalledWith(path, { binding: "v1", revision: 1, op: "attach", task_id: task.id, input: next })
    fireEvent.click(screen.getByText("更多操作"))
    fireEvent.change(screen.getByLabelText("任务进展"), { target: { value: "等截图" } })
    fireEvent.click(screen.getByText("保存进展"))
    expect(await screen.findByRole("alert")).toHaveTextContent("刷新核对")
    expect(post).toHaveBeenCalledTimes(3)
    expect(post).toHaveBeenLastCalledWith(path, { binding: "v1", revision: 2, op: "note", task_id: task.id, note: "等截图" })
  })

  it("opens an active rule automatically and skips unavailable rules", async () => {
    const observe = "/api/missions/observe?subscription_id=b&cc_id=cc-1"
    vi.mocked(api.get).mockImplementation(async path => {
      if (path === "/api/subscriptions") return [{ id: "b", source: { type: "group" } }]
      if (path === "/api/stands") return { stands: [] }
      if (path.startsWith("/api/cc?")) return { cc: [
        { id: "cc-1", stand_id: "analyst", state: "active", source: { ref: "b" } },
        { id: "cc-2", stand_id: "paused", state: "paused", source: { ref: "b" } },
      ] }
      if (path.startsWith("/api/missions/assist?")) return { binding: "v", revision: 0, tasks: [] }
      if (path === observe) return { truncated: false, suggestions: [
        { message_id: "msg1", action: "attach", group: "G001", reason: "引用链命中同组输入" },
      ] }
      return { records: [] }
    })
    renderWithQuery(<MissionObserver subscriptionId="b" />)
    const select = await screen.findByLabelText("助手和规则")
    expect(select).toHaveValue("cc-1")
    expect(screen.queryByText(/cc-2/)).not.toBeInTheDocument()
    await waitFor(() => expect(api.get).toHaveBeenCalledWith(observe))
    fireEvent.click(await screen.findByText(/查看触发消息/))
    expect(screen.getByText("可能属于已有任务")).toBeVisible()
    expect(screen.getByText("G001")).toBeVisible()
  })

  it("scopes the side list, supports archived lookup and selects without nested details", async () => {
    const select = vi.fn()
    renderWithQuery(<MissionPanelBody subscriptionId="b" view={{ kind: "list" }} onSelect={select} />)
    fireEvent.change(screen.getByLabelText("事项范围"), { target: { value: "received" } })
    fireEvent.click(screen.getByLabelText("包含已归档"))
    fireEvent.click(await screen.findByRole("button", { name: `选择事项：${record.goal}` }))
    expect(select).toHaveBeenCalledWith(record.id)
    expect(api.get).toHaveBeenCalledWith("/api/missions?subscription_id=b&scope=received&include_archived=true&offset=0&limit=20")
    expect(screen.queryByText("请补充监控情况。")).not.toBeInTheDocument()
  })

  it("routes independent Stand participants to their own chat and identifies the return sender", async () => {
    const sender = "standchat_reviewer"
    const continuation = { id: "result", from: sender, from_stand_id: "reviewer", to: "a", content: "已复核", created_at: record.updated_at }
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
    vi.mocked(api.get).mockImplementation(async (path) => {
      if (path === "/api/subscriptions") return subscriptions
      if (path === "/api/stands") return { stands: [{ id: "reviewer", name: "评审", path: "review", parent_id: "root", cc_count: 1 }] }
      return { record: { ...record, participants: ["a", sender] }, messages: [continuation] }
    })
    render(<QueryClientProvider client={client}>
      <MissionDetail id={record.id} subscriptionId="a" />
      <InternalMessageCard item={{ subscription_message: continuation } as InboxItem} onOpenMission={vi.fn()} />
    </QueryClientProvider>)
    expect(await screen.findByRole("link", { name: /评审.*独立对话/ })).toHaveAttribute("href", "/stand-chats/reviewer")
    expect(screen.getByText("评审 → 分析订阅")).toBeVisible()
    expect(screen.queryByText(/standchat_reviewer/)).not.toBeInTheDocument()
  })

  it("keeps the same Mission when following participant links", async () => {
    renderWithQuery(<MissionDetail id={record.id} subscriptionId="a" />)
    expect(await screen.findByText("请补充监控情况。")).toBeVisible()
    expect(screen.getByText("资源订阅 → 监控订阅")).toBeVisible()
    expect(screen.getByRole("link", { name: "监控订阅" })).toHaveAttribute("href", "/subscriptions/d?mission=mission-a")
    expect(screen.queryByText(/运行中|已确认 2 \/ 3|执行成功/)).not.toBeInTheDocument()
  })

  it("updates and archives the record without manipulating Inbox", async () => {
    const post = vi.spyOn(api, "post").mockResolvedValue(record)
    renderWithQuery(<MissionDetail id={record.id} subscriptionId="b" />)
    fireEvent.click(await screen.findByRole("button", { name: "编辑进展" }))
    fireEvent.change(screen.getByLabelText("进展摘要"), { target: { value: "停止推进，保留已有结论。" } })
    fireEvent.click(screen.getByRole("button", { name: "保存" }))
    await waitFor(() => expect(post).toHaveBeenCalledWith("/api/missions/mission-a/update", { progress: "停止推进，保留已有结论。" }))
    await waitFor(() => expect(screen.queryByLabelText("进展摘要")).not.toBeInTheDocument())
    fireEvent.click(screen.getByRole("button", { name: "归档事项" }))
    await waitFor(() => expect(post).toHaveBeenCalledWith("/api/missions/mission-a/archive", {}))
    expect(post).toHaveBeenCalledTimes(2)
  })

  it("does not show a selected record as context for an unrelated subscription", async () => {
    renderWithQuery(<MissionDetail id={record.id} subscriptionId="unrelated" />)
    expect(await screen.findByText(/此事项未关联当前订阅/)).toBeVisible()
    expect(screen.queryByText(record.goal)).not.toBeInTheDocument()
  })

  it("keeps the source and Mission action outside the received message bubble", async () => {
    const item = {
      id: "inbox-b", status: "processing",
      subscription_message: { id: "message-ab", from: "a", to: "b", content: "请确认资源。", mission_id: record.id, created_at: record.created_at },
    } as InboxItem
    const open = vi.fn()
    renderWithQuery(<InternalMessageCard item={item} onOpenMission={open} />)
    const source = await screen.findByText("分析订阅")
    expect(source).toBeVisible()
    expect(screen.getByText("内部消息")).toBeVisible()
    const body = screen.getByText("请确认资源。")
    expect(body).toBeVisible()
    expect(body.parentElement).not.toContainElement(source)
    expect(body.parentElement).not.toContainElement(screen.getByRole("button", { name: "查看关联事项" }))
    fireEvent.click(screen.getByRole("button", { name: "查看关联事项" }))
    expect(open).toHaveBeenCalledWith(record.id)
    expect(api.get).not.toHaveBeenCalledWith(expect.stringContaining("/api/missions/"))
  })
})
