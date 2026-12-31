import { useLayoutEffect, useRef, useState, type KeyboardEvent, type PointerEvent } from 'react'
import { clamp, parseHex, toHex, toHSV, type HSV } from './color'
import { Icon } from './icons'

type Dropper = new () => { open: () => Promise<{ sRGBHex: string }> }
const dropper = (window as { EyeDropper?: Dropper }).EyeDropper // 対応していないブラウザー(スマホなど)では出さない

/** 色を選ぶ面。面で鮮やかさと明るさ、帯で色合いを選ぶ。動かしている間も onChange で伝える。 */
export function ColorPanel({ value, onChange }: { value: string; onChange: (hex: string) => void }) {
  const [hsv, setHSV] = useState(() => toHSV(value)) // 灰色や黒にしても色合いを忘れないよう、16進数とは別に持つ
  const [typed, setTyped] = useState<string>()
  const area = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => { area.current?.focus({ preventScroll: true }) }, []) // 入力欄に合わせると、スマホでキーボードが出てしまう
  const hex = toHex(hsv)
  const set = (next: HSV) => { setHSV(next); setTyped(undefined); onChange(toHex(next)) }
  const setHex = (text: string) => {
    const next = toHSV(text)
    setHSV(next.s === 0 || next.v === 0 ? { ...next, h: hsv.h } : next)
    onChange(text)
  }

  /** 押した位置と、押したまま動かした位置を、左上を0・右下を1として渡す。 */
  const drag = (move: (x: number, y: number) => void) => {
    const at = (e: PointerEvent<HTMLElement>) => {
      const r = e.currentTarget.getBoundingClientRect()
      move(clamp((e.clientX - r.left) / r.width, 0, 1), clamp((e.clientY - r.top) / r.height, 0, 1))
    }
    return {
      onPointerDown: (e: PointerEvent<HTMLElement>) => { if (e.button === 0) { e.currentTarget.setPointerCapture(e.pointerId); at(e) } },
      onPointerMove: (e: PointerEvent<HTMLElement>) => { if (e.currentTarget.hasPointerCapture(e.pointerId)) at(e) },
    }
  }
  const keys = (move: (x: number, y: number) => void) => (e: KeyboardEvent) => {
    const way = ({ ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, 1], ArrowDown: [0, -1] } as Record<string, [number, number]>)[e.key]
    if (!way) return
    e.preventDefault()
    const step = e.shiftKey ? 10 : 1
    move(way[0] * step, way[1] * step)
  }
  return <div className="color-panel" onKeyDown={e => { if (e.key === 'Escape') e.preventDefault() /* 外側のダイアログまで閉じない */ }}>
    <div ref={area} className="color-area" style={{ backgroundColor: `hsl(${hsv.h} 100% 50%)` }} tabIndex={0} role="slider" aria-label="鮮やかさと明るさ"
      aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(hsv.s * 100)} aria-valuetext={`鮮やかさ${Math.round(hsv.s * 100)}%、明るさ${Math.round(hsv.v * 100)}%`}
      {...drag((x, y) => set({ ...hsv, s: x, v: 1 - y }))} onKeyDown={keys((x, y) => set({ ...hsv, s: clamp(hsv.s + x / 100, 0, 1), v: clamp(hsv.v + y / 100, 0, 1) }))}>
      <span className="thumb" style={{ left: `${hsv.s * 100}%`, top: `${(1 - hsv.v) * 100}%`, background: hex }} /></div>
    <div className="color-hue" tabIndex={0} role="slider" aria-label="色合い" aria-valuemin={0} aria-valuemax={360} aria-valuenow={Math.round(hsv.h)}
      {...drag(x => set({ ...hsv, h: x * 360 }))} onKeyDown={keys((x, y) => set({ ...hsv, h: clamp(hsv.h + x + y, 0, 360) }))}>
      <span className="thumb" style={{ left: `${hsv.h / 3.6}%`, background: `hsl(${hsv.h} 100% 50%)` }} /></div>
    <div className="color-code"><span className="swatch" style={{ background: hex }} />
      <input aria-label="カラーコード" spellCheck={false} autoCapitalize="none" autoComplete="off" maxLength={9} value={typed ?? hex}
        aria-invalid={typed !== undefined && !parseHex(typed) || undefined} onFocus={e => e.target.select()} onBlur={() => setTyped(undefined)}
        onChange={e => { setTyped(e.target.value); const c = parseHex(e.target.value); if (c) setHex(c) }}
        onKeyDown={e => { if (e.key === 'Enter') { e.preventDefault(); setTyped(undefined) } }} />
      {dropper && <button type="button" className="icon" aria-label="画面から色を取る" title="画面から色を取る"
        onClick={() => new dropper().open().then(r => { const c = parseHex(r.sRGBHex); if (c) { setTyped(undefined); setHex(c) } }, () => {}) /* 取り消したときは何もしない */}><Icon name="dropper" /></button>}</div>
  </div>
}
