// 集計結果を、ピボットテーブルの行と列に組み立てる。
import type { Field, Filter, PivotAxis, PivotConfig, PivotFn, PivotResult, PivotValue, Value } from './api'
import { fromDay, localMidnight, monthStart, toDay } from './dates.ts'

export const unitLabels = { year: '年', fiscal: '年度', quarter: '四半期', month: '月', week: '週', day: '日' } as const
export const fnLabels: Record<PivotFn, string> = { count: '件数', distinct: '種類の数', sum: '合計', avg: '平均', min: '最小', max: '最大' }

/** 期間の見出し。 */
export function periodLabel(unit: string, v: string): string {
  const [y, rest = ''] = v.split('-')
  switch (unit) {
    case 'year': return `${Number(v)}年`
    case 'fiscal': return `${Number(v)}年度`
    case 'quarter': { const last = Number(rest.slice(1)) * 3; return `${Number(y)}年${last - 2}〜${last}月` } // 「1Q」は年度の始まりによって指す月が変わるので、月で示す
    case 'month': return `${Number(y)}年${Number(rest)}月`
    case 'week': return `${v.replaceAll('-', '/')} の週`
    default: return v.replaceAll('-', '/')
  }
}

/** 期間の最初の日と、その次の期間の最初の日。 */
function periodRange(unit: string, v: string): [string, string] {
  const month = (first: string, n: number): [string, string] => [first, fromDay(monthStart(toDay(first), n))]
  switch (unit) {
    case 'year': return month(`${v}-01-01`, 12)
    case 'fiscal': return month(`${v}-04-01`, 12)
    case 'quarter': return month(`${v.slice(0, 4)}-${String(Number(v.slice(-1)) * 3 - 2).padStart(2, '0')}-01`, 3)
    case 'month': return month(`${v}-01`, 1)
    case 'week': return [v, fromDay(toDay(v) + 7)]
    default: return [v, fromDay(toDay(v) + 1)]
  }
}

/** 幅でまとめた数値の、次の区切り。 */
export const stepEnd = (v: Value, step: string, scale = 0) => (Number(v) + Number(step)).toFixed(scale)

/** 見出しの値に当てはまるレコードだけにする条件。field は計算結果の型にしたもの。 */
export function axisFilters(x: PivotAxis, field: Field, v: Value): Filter[] {
  const on = (op: string, value?: Value): Filter => ({ field: x.field, op, ...(value !== undefined && { value }) })
  if (field.type === 'boolean') return [on('eq', !!v)]
  if (v === null || v === undefined) return [on('empty')]
  if (x.step) return [on('gte', String(v)), on('lt', stepEnd(v, x.step, field.type === 'decimal' ? field.options.scale : 0))]
  if (field.type === 'datetime' || x.unit) {
    const [from, to] = periodRange(x.unit ?? 'day', String(v))
    return field.type === 'datetime' ? [on('gte', localMidnight(from)), on('lt', localMidnight(to))] : [on('gte', from), on('lt', to)]
  }
  return [on('eq', Array.isArray(v) ? v : String(v))]
}

/** 同じ項目への範囲の条件(年度と四半期など)を、いちばん狭いものだけにする。 */
export function narrow(filters: Filter[], numeric: (id: string) => boolean): Filter[] {
  const out: Filter[] = []
  for (const f of filters) {
    const i = f.op === 'gte' || f.op === 'lt' ? out.findIndex(x => x.field === f.field && x.op === f.op) : -1
    if (i < 0) { out.push(f); continue }
    const less = numeric(f.field) ? Number(f.value) < Number(out[i]!.value) : String(f.value) < String(out[i]!.value)
    if (less === (f.op === 'lt')) out[i] = f
  }
  return out
}

export interface Head { path: Value[]; key: string; index: number; depth: number; /** 下の段があるか */ branch: boolean; open: boolean; total: boolean }
export interface PivotLayout {
  rows: Head[]; columns: Head[]
  /** 列の見出しを段ごとに並べたもの */
  bands: { head: Head; level: number; span: number; rows: number; label: 'value' | 'subtotal' | 'total' }[][]
  cell: (r: Head, c: Head, value: number) => string | null
  /** 見せ方(割合)を適用した数。割合にできない集計方法なら undefined */
  ratio: (r: Head, c: Head, value: number) => number | null | undefined
  heat: (r: Head, c: Head, value: number) => number
}

export const pathKey = (p: Value[]) => JSON.stringify(p)
export const canShare = (v: PivotValue) => v.fn === 'sum' || v.fn === 'count'

/** compare は、同じ段の見出しの値を比べる。axis は0から数えた段。 */
export function layout(result: PivotResult, config: PivotConfig, closed: Set<string>, compare: (side: 'rows' | 'columns', axis: number, a: Value, b: Value) => number): PivotLayout {
  const values = config.values?.length ? config.values : [{ fn: 'count' as const }]
  const cells = new Map(result.cells.map(c => [c.r + '/' + c.c, c.v]))
  const at = (r: number, c: number, v: number) => cells.get(r + '/' + c)?.[v] ?? null
  const top = { rows: result.rows.findIndex(p => !p.length), columns: result.columns.findIndex(p => !p.length) }

  const tree = (side: 'rows' | 'columns') => {
    const depth = config[side].length
    const kids = new Map<string, { path: Value[]; index: number }[]>()
    result[side].forEach((path, index) => {
      if (!path.length) return
      const k = pathKey(path.slice(0, -1))
      kids.set(k, [...(kids.get(k) ?? []), { path, index }])
    })
    const amount = (i: number) => { const v = side === 'rows' ? at(i, top.columns, 0) : at(top.rows, i, 0); return v === null ? null : Number(v) }
    const byValue = config.order && side === 'rows' && values[0]!.fn !== 'min' && values[0]!.fn !== 'max'
    for (const [, list] of kids) {
      list.sort((a, b) => {
        const n = a.path.length - 1
        const x = a.path[n], y = b.path[n]
        if (byValue) {
          const p = amount(a.index), q = amount(b.index)
          if (p !== q) return p === null ? 1 : q === null ? -1 : config.order === 'asc' ? p - q : q - p
        }
        if (x === null || y === null) return x === y ? 0 : x === null ? 1 : -1 // 空は最後
        return compare(side, n, x!, y!)
      })
    }
    const out: Head[] = []
    const walk = (parent: Value[]) => {
      for (const { path, index } of kids.get(pathKey(parent)) ?? []) {
        const key = pathKey(path)
        const branch = path.length < depth
        const open = branch && !closed.has(side + key)
        const head: Head = { path, key, index, depth: path.length, branch, open, total: branch }
        if (side === 'rows') { out.push(head); if (open) walk(path) } else { if (open) walk(path); out.push(head) } // 列の小計は後ろに置く
      }
    }
    walk([])
    if (top[side] >= 0) out.push({ path: [], key: '[]', index: top[side], depth: 0, branch: false, open: false, total: true })
    return out
  }
  const rows = tree('rows'), columns = tree('columns')

  const bands: PivotLayout['bands'] = []
  const levels = config.columns.length
  for (let level = 0; level < levels; level++) {
    const band: PivotLayout['bands'][number] = []
    for (let i = 0; i < columns.length;) {
      const c = columns[i]!
      if (c.depth <= level) { // 総計や、上の段の小計。下の段までつなげる
        if (c.depth === level && (level === 0 || c.open)) band.push({ head: c, level, span: 1, rows: levels - level, label: c.depth ? 'subtotal' : 'total' })
        i++
        continue
      }
      const key = pathKey(c.path.slice(0, level + 1))
      let j = i
      while (j < columns.length && columns[j]!.depth > level && pathKey(columns[j]!.path.slice(0, level + 1)) === key) j++
      const self = columns.slice(i, j).find(x => x.key === key)
      const leaf = !!self && !self.open // 閉じた見出しは、下の段までつなげる
      band.push({ head: self ?? c, level, span: j - i, rows: leaf ? levels - level : 1, label: 'value' })
      i = j
    }
    bands.push(band)
  }

  const cell = (r: Head, c: Head, v: number) => at(r.index, c.index, v)
  const ratio = (r: Head, c: Head, v: number) => {
    if (!config.show || !canShare(values[v]!)) return undefined
    const whole = Number(config.show === 'row' ? at(r.index, top.columns, v) : config.show === 'column' ? at(top.rows, c.index, v) : at(top.rows, top.columns, v))
    const x = cell(r, c, v)
    return x === null || !whole ? null : Number(x) / whole
  }
  const amount = (r: Head, c: Head, v: number) => { const p = ratio(r, c, v); return p === undefined ? Number(cell(r, c, v) ?? NaN) : (p ?? NaN) }
  // 色は小計と総計を除いた値の中で比べる
  const range = values.map((_, v) => {
    let lo = 0, hi = 0
    for (const r of rows) for (const c of columns) if (!(r.total && rows.length > 1) && !(c.total && columns.length > 1)) { const n = amount(r, c, v); if (n < lo) lo = n; if (n > hi) hi = n }
    return Math.max(-lo, hi)
  })
  const heat = (r: Head, c: Head, v: number) => {
    if (!config.heat || (r.total && rows.length > 1) || (c.total && columns.length > 1) || values[v]!.fn === 'min' || values[v]!.fn === 'max') return 0
    const n = amount(r, c, v)
    return range[v] && !Number.isNaN(n) ? n / range[v]! : 0
  }
  return { rows, columns, bands, cell, ratio, heat }
}

/** 値の集計方法として選べるもの。field は計算結果の型にしたもの。 */
export function fnsFor(field?: Field): PivotFn[] {
  if (!field) return ['count']
  if (field.type === 'integer' || field.type === 'decimal') return ['sum', 'avg', 'min', 'max', 'count', 'distinct']
  if (field.type === 'date' || field.type === 'datetime') return ['count', 'min', 'max', 'distinct']
  return ['count', 'distinct']
}
