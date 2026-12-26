// 一覧の見せ方の設定を扱う。
import type { Field, Filter, Obj, PivotConfig, Sort, ViewConfig } from './api'

export interface Look extends ViewConfig { columns: string[]; filters: Filter[]; sort: Sort[]; pinned: string[]; widths: Record<string, number> }

const compact = <T extends object>(o: T | undefined): T | undefined => {
  const e = Object.entries(o ?? {}).filter(([, v]) => v !== undefined && v !== '' && v !== false && v !== null).sort(([a], [b]) => (a < b ? -1 : 1))
  return e.length ? (Object.fromEntries(e) as T) : undefined
}

/** 設定を同じ形にそろえる。なくなった項目の指定は取り除く。 */
export function tidy(object: Obj, c?: Partial<ViewConfig>): Look {
  const has = (id?: string) => !!id && object.fields.some(f => f.id === id)
  const all = object.fields.map(f => f.id)
  let columns = (c?.columns ?? []).filter(has)
  if (columns.join() === all.join()) columns = []
  const out: Look = {
    columns, filters: (c?.filters ?? []).filter(f => has(f.field)),
    sort: (c?.sort ?? []).filter(s => has(s.field) || s.field === 'createdAt' || s.field === 'updatedAt'),
    pinned: (c?.pinned ?? []).filter(has),
    widths: Object.fromEntries(Object.entries(c?.widths ?? {}).filter(([id]) => has(id)).sort(([a], [b]) => (a < b ? -1 : 1))),
  }
  if (c?.mode) out.mode = c.mode
  const card = compact({ group: has(c?.card?.group) ? c!.card!.group : undefined })
  if (card) out.card = card
  const w = c?.wbs
  const wbs = compact(w && { ...w, ...Object.fromEntries((['start', 'end', 'progress', 'tree', 'depends'] as const).map(k => [k, has(w[k]) ? w[k] : undefined])) })
  if (wbs) out.wbs = wbs
  if (c?.pivot) {
    const p = c.pivot
    const pivot: PivotConfig = {
      rows: (p.rows ?? []).filter(x => has(x.field)).map(x => compact(x)!), columns: (p.columns ?? []).filter(x => has(x.field)).map(x => compact(x)!),
      values: (p.values ?? []).filter(v => !v.field || has(v.field)).map(x => compact(x)!),
    }
    if (p.show) pivot.show = p.show
    if (p.order) pivot.order = p.order
    if (p.heat) pivot.heat = true
    if (pivot.rows.length || pivot.columns.length || pivot.values!.length) out.pivot = pivot
  }
  return out
}

/** 書いた順によらない比較のため、キーを並べ替えて文字列にする。 */
const stable = (v: unknown): string => JSON.stringify(v, (_, x: unknown) =>
  x && typeof x === 'object' && !Array.isArray(x) ? Object.fromEntries(Object.entries(x).sort(([a], [b]) => (a < b ? -1 : 1))) : x)
export const sameLook = (a: Look, b: Look) => stable(a) === stable(b)

/** レコードの見出しになる項目。サーバーと同じく、決めていなければ最初の文字列の項目。 */
export const titleField = (object: Obj) => object.fields.find(f => f.id === object.titleFieldId) ?? object.fields.find(f => f.type === 'text')

/** 表示する項目を、固定した列を先頭にして並べる。 */
export function shownFields(object: Obj, look: Look): Field[] {
  const order = look.columns.length ? look.columns : object.fields.map(f => f.id)
  return [...order.filter(id => look.pinned.includes(id)), ...order.filter(id => !look.pinned.includes(id))].flatMap(id => object.fields.find(f => f.id === id) ?? [])
}

/** 列の並びの中で id を target の前か後ろに移す。固定された列の並びに入れたら、固定する。 */
export function moveColumn(object: Obj, look: Look, id: string, target: string, after: boolean): Partial<Look> {
  if (id === target) return {}
  const order = shownFields(object, look).map(f => f.id).filter(x => x !== id)
  order.splice(order.indexOf(target) + (after ? 1 : 0), 0, id)
  const pinned = look.pinned.filter(x => x !== id)
  if (look.pinned.includes(target)) pinned.push(id)
  return { columns: order, pinned: order.filter(x => pinned.includes(x)) }
}

/** 見出しを押したときの並べ替え。昇順 → 降順 → 解除。add なら、ほかの列の並べ替えに追加する。 */
export function toggleSort(sort: Sort[], id: string, add: boolean): Sort[] {
  const cur = sort.find(s => s.field === id)
  const next: Sort[] = !cur ? [{ field: id }] : !cur.desc ? [{ field: id, desc: true }] : []
  if (!add) return sort.length > 1 && cur ? [{ field: id }] : next
  return cur ? sort.flatMap(s => (s === cur ? next : [s])) : [...sort, ...next]
}
