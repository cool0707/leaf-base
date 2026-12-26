// WBS とガントチャートの計算。日付は dates.ts の日数で扱い、終了日はその日を含む。
import type { Rec, Value, WbsConfig } from './api'
import { monthStart, parts, weekday } from './dates.ts'

export interface Node {
  id: string; rec?: Rec; /** 項目でまとめた見出しのときの値 */ group?: Value
  no: string; depth: number; children: Node[]
  start: number | null; end: number | null
  /** 0〜1 */
  progress: number | null
  /** 日付が、下の作業から求めたものか */
  rolled: boolean
}

export interface Reader { day: (v: Value) => number | null; ratio: boolean }

/** 進捗が 0〜1 の割合で入っているか、0〜100 で入っているか。整数の項目は常に 0〜100。 */
export const isRatio = (integer: boolean, values: Value[]) => !integer && values.every(v => v === null || v === undefined || Math.abs(Number(v)) <= 1)

export function build(records: Rec[], c: WbsConfig, tree: 'parent' | 'group' | undefined, read: Reader): Node[] {
  const num = (v: Value) => (v === null || v === undefined || v === '' ? null : Math.min(1, Math.max(0, Number(v) / (read.ratio ? 1 : 100))))
  const node = (r: Rec): Node => {
    const s = c.start ? read.day(r.values[c.start]) : null, e = c.end ? read.day(r.values[c.end]) : null
    return { id: r.id, rec: r, no: '', depth: 0, children: [], start: s ?? e, end: e ?? s, progress: c.progress ? num(r.values[c.progress]) : null, rolled: false }
  }
  const nodes = new Map(records.map(r => [r.id, node(r)]))
  const roots: Node[] = []
  if (tree === 'group') {
    const groups = new Map<string, Node>()
    for (const r of records) {
      const v = r.values[c.tree!] ?? null
      const key = JSON.stringify(v)
      let g = groups.get(key)
      if (!g) { g = { id: 'group:' + key, group: v, no: '', depth: 0, children: [], start: null, end: null, progress: null, rolled: true }; groups.set(key, g); roots.push(g) }
      g.children.push(nodes.get(r.id)!)
    }
  } else {
    for (const r of records) {
      const parent = tree === 'parent' ? nodes.get(String(r.values[c.tree!] ?? '')) : undefined
      // 親をたどって自分に戻るときは、一番上に置く
      let loop = false
      for (let p = parent, seen = new Set<string>(); p; p = nodes.get(String(p.rec!.values[c.tree!] ?? ''))) {
        if (p.id === r.id) { loop = true; break }
        if (seen.has(p.id)) break
        seen.add(p.id)
      }
      ;(parent && !loop ? parent.children : roots).push(nodes.get(r.id)!)
    }
  }
  const finish = (n: Node, no: string, depth: number) => {
    n.no = no; n.depth = depth
    n.children.forEach((x, i) => finish(x, `${no}.${i + 1}`, depth + 1))
    if (!n.children.length) return
    const dated = n.children.filter(x => x.start !== null)
    if (n.start === null && dated.length) {
      n.start = Math.min(...dated.map(x => x.start!)); n.end = Math.max(...dated.map(x => x.end!)); n.rolled = true
    }
    if (n.progress === null && c.progress) n.progress = average(n.children)
  }
  roots.forEach((n, i) => finish(n, String(i + 1), 0))
  return roots
}

export const span = (n: Node) => (n.start === null ? 0 : Math.max(1, n.end! - n.start + 1))
/** 日数で重みを付けた進捗の平均。 */
export function average(list: Node[]): number | null {
  const dated = list.filter(n => n.start !== null)
  const days = dated.reduce((a, n) => a + span(n), 0)
  return days ? dated.reduce((a, n) => a + span(n) * (n.progress ?? 0), 0) / days : null
}

export const leaves = (list: Node[]): Node[] => list.flatMap(n => (n.children.length ? leaves(n.children) : [n]))
export const flatten = (list: Node[], closed: Set<string>): Node[] => list.flatMap(n => [n, ...(closed.has(n.id) ? [] : flatten(n.children, closed))])

/** today の始まりまでに終わっているはずの割合。 */
export function planned(list: Node[], today: number): number | null {
  const dated = list.filter(n => n.start !== null)
  const days = dated.reduce((a, n) => a + span(n), 0)
  return days ? dated.reduce((a, n) => a + Math.min(span(n), Math.max(0, today - n.start!)), 0) / days : null
}

export const late = (n: Node, today: number) => n.end !== null && n.end < today && (n.progress ?? 0) < 1

/** 進捗線(イナズマ線)が通る位置。予定どおりの作業は today の線の上になる。 */
export function linePoint(n: Node, today: number): number | null {
  if (n.start === null) return null
  const p = n.progress ?? 0
  if ((p >= 1 && n.start + span(n) <= today) || (p <= 0 && n.start >= today)) return today
  return n.start + span(n) * p
}

export interface Tick { from: number; to: number; label: string }
export const scales = { day: 26, week: 11, month: 4 } as const

/** 表示する期間。前後に余白を付け、月の区切りにそろえる。 */
export function range(nodes: Node[], today: number): [number, number] {
  const dated = nodes.filter(n => n.start !== null)
  const lo = dated.reduce((a, n) => Math.min(a, n.start!), dated.length ? Infinity : today), hi = dated.reduce((a, n) => Math.max(a, n.end!), dated.length ? -Infinity : today)
  const from = monthStart(lo - 3), to = monthStart(hi + 10, 1)
  return [from, Math.min(to, from + 366 * 10)] // 日付の入力間違いで、極端に広がらないようにする
}

export function ticks(from: number, to: number, scale: keyof typeof scales): { top: Tick[]; bottom: Tick[] } {
  const top: Tick[] = [], bottom: Tick[] = []
  for (let n = from; n < to;) {
    const { y, m } = parts(n)
    const next = scale === 'month' ? monthStart(n, 13 - m) : monthStart(n, 1)
    top.push({ from: n, to: Math.min(next, to), label: scale === 'month' ? `${y}年` : `${y}年${m}月` })
    n = next
  }
  for (let n = from; n < to;) {
    const { m, d } = parts(n)
    const next = scale === 'day' ? n + 1 : scale === 'week' ? n + 7 - ((weekday(n) + 6) % 7) : monthStart(n, 1)
    bottom.push({ from: n, to: Math.min(next, to), label: scale === 'day' ? String(d) : scale === 'week' ? `${m}/${d}` : `${m}月` })
    n = next
  }
  return { top, bottom }
}

