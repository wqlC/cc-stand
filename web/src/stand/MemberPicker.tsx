import { useCallback, useId, useLayoutEffect, useRef, useState } from "react"
import { createPortal } from "react-dom"
import { Bot, Check, UserRound } from "lucide-react"
import { Input } from "@/components/ui/input"

type Props = {
  people: Map<string, string> & { bots: Set<string> }
  ids: string[]
  setIDs: (next: string[]) => void
}

export function MemberPicker({ people, ids, setIDs }: Props) {
  const listId = useId()
  const input = useRef<HTMLInputElement>(null)
  const menu = useRef<HTMLDivElement>(null)
  const [active, setActive] = useState(-1)
  const [search, setSearch] = useState("")
  const [dialog, setDialog] = useState<HTMLElement | null>(null)
  const open = () => setDialog(input.current?.closest<HTMLElement>('[role="dialog"]') ?? null)
  const close = useCallback(() => { setActive(-1); setDialog(null); setSearch("") }, [])
  const selected = ids.map(id => id.trim())
  const toggle = (id: string) => setIDs(selected.includes(id) ? ids.filter(v => v.trim() !== id) : [...ids, id])

  // Mount alongside the scrolling form, inside the dialog's focus boundary.
  useLayoutEffect(() => {
    const anchor = input.current
    const list = menu.current
    if (!dialog || !anchor || !list) return
    function position() {
      if (!dialog || !anchor || !list) return
      const box = dialog.getBoundingClientRect()
      const field = anchor.getBoundingClientRect()
      const below = box.bottom - field.bottom
      const above = field.top - box.top
      const flip = below < 232 && above > below
      Object.assign(list.style, {
        left: field.left - box.left - dialog.clientLeft + "px",
        width: field.width + "px",
        top: flip ? "auto" : field.bottom - box.top - dialog.clientTop + 5 + "px",
        bottom: flip ? box.bottom - field.top - dialog.clientTop + 5 + "px" : "auto",
        maxHeight: Math.max(0, Math.min(220, (flip ? above : below) - 12)) + "px",
      })
    }
    function scroll(event: Event) {
      if (event.target instanceof Element && event.target.contains(anchor) && event.target !== anchor) close()
    }
    function outside(event: PointerEvent) {
      if (event.target !== anchor && !list?.contains(event.target as Node)) close()
    }
    position()
    window.addEventListener("resize", position)
    document.addEventListener("scroll", scroll, true)
    document.addEventListener("pointerdown", outside, true)
    return () => {
      window.removeEventListener("resize", position)
      document.removeEventListener("scroll", scroll, true)
      document.removeEventListener("pointerdown", outside, true)
    }
  }, [dialog, close])

  const query = search.trim().toLowerCase()
  const hits = dialog ? [...people].filter(([, name]) => name.toLowerCase().includes(query)) : []
  return <div className="min-w-0" data-select-open={!!dialog}
    onKeyDown={e => {
      if (e.target !== input.current || e.nativeEvent.isComposing) return
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault()
        open()
        const next = Math.max(0, Math.min(hits.length - 1, active + (e.key === "ArrowDown" ? 1 : -1)))
        setActive(next)
        menu.current?.querySelectorAll("button")[next]?.scrollIntoView?.({ block: "nearest" })
      }
      if (dialog && e.key === "Enter") {
        e.preventDefault()
        menu.current?.querySelectorAll("button")[active]?.click()
      }
      if (dialog && e.key === "Escape") {
        e.preventDefault()
        e.stopPropagation()
        close()
      }
    }}>
    <Input ref={input} aria-label="搜索群成员" aria-expanded={!!dialog} role="combobox"
      aria-controls={dialog ? listId : undefined} aria-activedescendant={hits[active] ? listId + "-active" : undefined}
      placeholder="搜索姓名、昵称或机器人名称" value={search}
      onBlur={close} onFocus={open} onClick={open}
      onChange={e => { setActive(-1); setSearch(e.target.value); open() }} />
    <div className="flex h-8 items-center gap-1.5 overflow-x-auto whitespace-nowrap text-xs">
      {!ids.length && <span className="text-text-muted">可多选成员和机器人</span>}
      {selected.map((id, index) => <button type="button" key={index} className="shrink-0 rounded-md bg-primary/10 px-2 py-1 text-primary"
        onClick={() => toggle(id)}>{people.get(id) || "未解析成员 " + (index + 1)} ×</button>)}
    </div>
    {dialog && createPortal(<div ref={menu} id={listId} role="group" aria-label="通讯录候选"
      className="absolute z-10 overflow-y-auto overscroll-contain rounded-md border border-border bg-surface p-1 shadow-lg"
      onMouseDown={e => e.preventDefault()}>
      {!hits.length && <p className="p-2 text-xs text-text-muted">没有匹配的成员或机器人</p>}
      {[true, false].map(bot => {
        const rows = hits.filter(([id]) => people.bots.has(id) === bot)
        if (!rows.length) return null
        const Icon = bot ? Bot : UserRound
        return <div key={String(bot)}>
          <div className="flex items-center gap-1 px-2 py-1 text-xs text-text-muted">
            <Icon className="size-3.5" />{bot ? "群机器人" : "群成员"} · {rows.length}
          </div>
          {rows.map(([id, name]) => <button key={id} type="button" tabIndex={-1} aria-pressed={selected.includes(id)}
            id={hits[active]?.[0] === id ? listId + "-active" : undefined}
            data-active={hits[active]?.[0] === id} disabled={!selected.includes(id) && ids.length >= 32} onClick={() => toggle(id)}
            className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-sm data-[active=true]:bg-surface-muted hover:bg-surface-muted aria-pressed:text-primary disabled:opacity-50">
            <span className="truncate">{name}</span>{selected.includes(id) && <Check className="size-4 shrink-0" />}
          </button>)}
        </div>
      })}
    </div>, dialog)}
  </div>
}
