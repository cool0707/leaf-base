import { useEffect, useRef, useState, type KeyboardEvent, type PointerEvent as ReactPointerEvent } from 'react'
import { get, type Field, type Rec, type RecPage, type Value } from './api'
import { asValue, Display, FieldInput, isComputed, isNumeric, isSortable, normalize, same } from './fields'
import { ColumnFilter, type LoadValues } from './Filters'
import { Icon } from './icons'
import { defaultWidth, useWidth, type ListProps } from './list'
import { Pending, Popover, useLoad } from './ui'
import { moveColumn, shownFields, toggleSort, type Look } from './view'

const OPEN = 40 // 詳細を開くボタンの列の幅
const sizes = [50, 100, 200, 500]
const sizeKey = 'leaf.size'
const clampWidth = (w: number) => Math.min(2000, Math.max(40, Math.round(w)))

export function TableView(p: ListProps & { load: LoadValues; refs: Record<string, string>; onEmpty: React.ReactNode }) {
  const { app, object, schema, look, patch, editable, recordId, open, save, revision, url, loaded } = p
  const [size, setSize] = useState(() => { const n = Number(localStorage.getItem(sizeKey)); return sizes.includes(n) ? n : 50 })
  const condition = url('records', { limit: String(size) })
  const [at, setAt] = useState({ condition, offset: 0 }) // 条件が変わったら先頭のページに戻る
  const offset = at.condition === condition ? at.offset : 0
  const setOffset = (n: number) => setAt({ condition, offset: n })
  const { data, error, setData } = useLoad(() => get<RecPage>(url('records', { limit: String(size), offset: String(offset) })), [condition, offset, schema.version, revision])
  useEffect(() => { if (data) loaded(data.total, data.refs) }, [data, loaded])
  // 最後のページの全件が消えたら前のページに戻る
  useEffect(() => { if (data && offset > 0 && offset >= data.total) setOffset(Math.max(0, Math.ceil(data.total / size) - 1) * size) }, [data, offset]) // eslint-disable-line react-hooks/exhaustive-deps

  const [box, room, boxEl] = useWidth()
  useEffect(() => { boxEl?.scrollTo({ top: 0 }) }, [boxEl, condition, offset])
  const table = useRef<HTMLTableElement>(null)
  const [menu, setMenu] = useState<{ field: Field; anchor: HTMLElement }>()
  const [drag, setDrag] = useState<string>()
  const [drop, setDrop] = useState<{ id: string; after: boolean }>()
  const [resizing, setResizing] = useState<{ id: string; width: number }>()

  const shown = shownFields(object, look)
  const widthOf = (f: Field) => (resizing?.id === f.id ? resizing.width : look.widths[f.id] ?? defaultWidth(f, asValue(f).type))
  const total = shown.reduce((a, f) => a + widthOf(f), OPEN)
  // 固定した列で画面が埋まって動かせなくならないよう、画面の6割までにする
  const left = new Map<string, number>()
  let edge = OPEN
  for (const f of shown) {
    if (!look.pinned.includes(f.id) || (room && edge + widthOf(f) > room * 0.6)) break
    left.set(f.id, edge)
    edge += widthOf(f)
  }
  const lastPinned = [...left.keys()].at(-1)
  const stick = (f: Field) => (left.has(f.id) ? { className: 'pinned' + (f.id === lastPinned ? ' edge' : ''), style: { left: left.get(f.id) } } : { className: '', style: undefined })

  const setWidth = (id: string, w: number) => patch({ widths: { ...look.widths, [id]: clampWidth(w) } })
  const resize = (f: Field) => (e: ReactPointerEvent<HTMLElement>) => {
    if (e.button) return
    e.preventDefault(); e.stopPropagation()
    const el = e.currentTarget, x = e.clientX, from = widthOf(f)
    let w = from
    el.setPointerCapture(e.pointerId)
    const move = (m: PointerEvent) => { w = clampWidth(Math.max(60, from + m.clientX - x)); setResizing({ id: f.id, width: w }) }
    const end = () => { el.removeEventListener('pointermove', move); setResizing(undefined); if (w !== from) setWidth(f.id, w) }
    el.addEventListener('pointermove', move)
    el.addEventListener('lostpointercapture', end, { once: true })
  }
  /** 見えている行の内容が収まる幅にする。 */
  const fit = (f: Field) => {
    const i = shown.indexOf(f) + 2
    const measure = document.createRange()
    let w = 60
    for (const el of table.current!.querySelectorAll(`tr > :nth-child(${i}) :is(.view, .th-label)`)) {
      measure.selectNodeContents(el)
      w = Math.max(w, measure.getBoundingClientRect().width + (el.matches('.view') ? 22 : 52))
    }
    setWidth(f.id, Math.min(800, w + 1))
  }

  const saveCell = async (rec: Rec, field: Field, value: Value): Promise<boolean> => {
    if (same(rec.values[field.id], value)) return true
    const page = await save(rec, { [field.id]: normalize(value) })
    if (page && page !== 'stale') setData(d => d && { ...d, records: d.records.map(r => (r.id === rec.id ? page.records[0]! : r)), refs: { ...d.refs, ...page.refs } })
    return !!page
  }

  if (!data) return <Pending error={error} />
  const last = Math.max(0, Math.ceil(data.total / size) - 1) * size
  const dropped = (f: Field) => (drop?.id === f.id && drag !== f.id ? (drop.after ? ' drop-after' : ' drop-before') : '')
  return <>
    {error !== undefined && <Pending error={error} />}
    <div className="scroll" ref={box}><table className="grid" ref={table} style={{ width: `max(100%, ${total}px)` }}>
      <colgroup><col style={{ width: OPEN }} />{shown.map(f => <col key={f.id} style={{ width: widthOf(f) }} />)}<col /></colgroup>
      <thead><tr><th className={'open pinned' + (lastPinned ? '' : ' edge')} style={{ left: 0 }} />{shown.map(f => {
        const s = look.sort.findIndex(x => x.field === f.id), sort = look.sort[s]
        const sortable = isSortable(asValue(f).type), filtered = look.filters.some(x => x.field === f.id)
        const pin = stick(f)
        return <th key={f.id} aria-sort={sort ? (sort.desc ? 'descending' : 'ascending') : undefined} style={pin.style}
          className={`${isNumeric(asValue(f).type) ? 'num ' : ''}${pin.className}${dropped(f)}${drag === f.id ? ' dragging' : ''}`} draggable={!resizing}
          onDragStart={e => { setDrag(f.id); setMenu(undefined); e.dataTransfer.effectAllowed = 'move'; e.dataTransfer.setData('text/plain', f.label) }}
          onDragEnd={() => { setDrag(undefined); setDrop(undefined) }}
          onDragOver={e => {
            if (!drag) return
            e.preventDefault()
            const r = e.currentTarget.getBoundingClientRect(), after = e.clientX > r.left + r.width / 2
            if (drop?.id !== f.id || drop.after !== after) setDrop({ id: f.id, after })
          }}
          onDrop={e => { e.preventDefault(); if (drag && drop) patch(moveColumn(object, look, drag, drop.id, drop.after)); setDrag(undefined); setDrop(undefined) }}>
          <div className="th"><button className="th-sort" disabled={!sortable} title={sortable ? `${f.label}\nクリックで並べ替え、Shift+クリックで並べ替えに追加` : f.label} onClick={e => patch({ sort: toggleSort(look.sort, f.id, e.shiftKey) })}>
            <span className="th-label">{f.label}</span>{sort && <span className="rank"><Icon name={sort.desc ? 'down' : 'up'} />{look.sort.length > 1 && <small>{s + 1}</small>}</span>}</button>
            <button className={'icon th-menu' + (filtered ? ' on' : '')} aria-label={`${f.label}のメニュー${filtered ? '(絞り込み中)' : ''}`} aria-haspopup="dialog" aria-expanded={menu?.field.id === f.id} onClick={e => setMenu(menu?.field.id === f.id ? undefined : { field: f, anchor: e.currentTarget })}><Icon name={filtered ? 'filter' : 'more'} /></button></div>
          <span className="grip" onPointerDown={resize(f)} onDoubleClick={() => fit(f)} title="ドラッグで幅を変更、ダブルクリックで内容に合わせる" /></th>
      })}<th /></tr></thead>
      <tbody>{data.records.map(r => <tr key={r.id} className={`${r.id === recordId ? 'current' : ''} ${r.action ? 'row-' + r.action.toLowerCase() : ''}`}>
        <td className={'open pinned' + (lastPinned ? '' : ' edge')} style={{ left: 0 }}><button className="icon" aria-label={`${r.title || '無題'}の詳細を開く`} onClick={() => open(r.id)}><Icon name="open" /></button></td>
        {shown.map(f => <Cell key={f.id} appId={app.id} field={f} rec={r} refs={data.refs} pin={stick(f)} editable={editable && r.action !== 'DELETE'} save={v => saveCell(r, f, v)} />)}<td /></tr>)}</tbody>
    </table>
      {data.records.length === 0 && <div className="empty">{p.onEmpty}</div>}
    </div>
    <div className="pager"><span className="grow">{data.total.toLocaleString()}件{data.total > 0 && `中 ${(offset + 1).toLocaleString()}〜${Math.min(offset + size, data.total).toLocaleString()}件`}</span>
      <label className="row"><span className="muted">1ページ</span><select value={size} onChange={e => { localStorage.setItem(sizeKey, e.target.value); setSize(Number(e.target.value)) }}>{sizes.map(n => <option key={n} value={n}>{n}件</option>)}</select></label>
      <button className="icon" aria-label="先頭のページ" disabled={offset === 0} onClick={() => setOffset(0)}><Icon name="first" /></button>
      <button disabled={offset === 0} onClick={() => setOffset(offset - size)}>前へ</button>
      <button disabled={offset >= last} onClick={() => setOffset(offset + size)}>次へ</button>
      <button className="icon" aria-label="最後のページ" disabled={offset >= last} onClick={() => setOffset(last)}><Icon name="last" /></button></div>
    {menu && shown.some(f => f.id === menu.field.id) && <Popover key={menu.field.id} anchor={menu.anchor} label={`${menu.field.label}のメニュー`} className="colmenu" onClose={() => setMenu(undefined)}>
      <ColumnMenu {...p} field={menu.field} fit={() => fit(menu.field)} close={() => { setMenu(undefined); menu.anchor.focus() }} /></Popover>}
  </>
}

function ColumnMenu({ app, object, look, patch, field: f, fit, close, load, refs }: { app: ListProps['app']; object: ListProps['object']; look: Look; patch: ListProps['patch']; field: Field; fit: () => void; close: () => void; load: LoadValues; refs: Record<string, string> }) {
  const order = shownFields(object, look).map(x => x.id)
  const i = order.indexOf(f.id), pinned = look.pinned.includes(f.id)
  const sort = look.sort.find(s => s.field === f.id)
  const others = look.sort.some(s => s.field !== f.id)
  const same = (id?: string) => !!id && look.pinned.includes(id) === pinned // 固定した列とそうでない列はまたがない
  const act = (c: Partial<Look>) => { patch(c); close() }
  return <>
    <strong className="title">{f.label}</strong>
    {isSortable(asValue(f).type) && <div className="items">
      <button aria-pressed={!!sort && !sort.desc} onClick={() => act({ sort: [{ field: f.id }] })}><Icon name="up" />昇順で並べ替え</button>
      <button aria-pressed={!!sort?.desc} onClick={() => act({ sort: [{ field: f.id, desc: true }] })}><Icon name="down" />降順で並べ替え</button>
      {others && !sort && <button onClick={() => act({ sort: [...look.sort, { field: f.id }] })}><Icon name="view" />並べ替えに追加</button>}
      {sort && <button onClick={() => act({ sort: look.sort.filter(s => s !== sort) })}><Icon name="close" />並べ替えを解除</button>}
    </div>}
    <div className="items">
      <button onClick={() => act({ pinned: pinned ? look.pinned.filter(x => x !== f.id) : [...look.pinned, f.id] })}><Icon name="pin" />{pinned ? '固定を解除' : '左端に固定'}</button>
      <button disabled={!same(order[i - 1])} onClick={() => act(moveColumn(object, look, f.id, order[i - 1]!, false))}><Icon name="left" />左へ移動</button>
      <button disabled={!same(order[i + 1])} onClick={() => act(moveColumn(object, look, f.id, order[i + 1]!, true))}><Icon name="right" />右へ移動</button>
      <button onClick={() => { fit(); close() }}><Icon name="fit" />幅を内容に合わせる</button>
      <button disabled={order.length < 2} onClick={() => act({ columns: order.filter(x => x !== f.id), pinned: look.pinned.filter(x => x !== f.id) })}><Icon name="hide" />この列を非表示</button>
    </div>
    <div className="section"><strong><Icon name="filter" />絞り込み</strong>
      <ColumnFilter appId={app.id} field={f} filters={look.filters} refs={refs} load={load} onChange={filters => patch({ filters })} /></div>
  </>
}

function Cell({ appId, field, rec, refs, editable, save, pin }: { appId: string; field: Field; rec: Rec; refs: Record<string, string>; editable: boolean; save: (v: Value) => Promise<boolean>; pin: { className: string; style?: { left?: number } } }) {
  const computed = isComputed(field) || !!field.readOnly
  const [draft, setDraft] = useState<{ value: Value }>()
  const td = useRef<HTMLTableCellElement>(null)
  const busy = useRef(false)
  const value = rec.values[field.id]

  const begin = () => {
    if (!editable || computed || draft || busy.current) return
    if (field.type === 'boolean') { busy.current = true; void save(!value).finally(() => { busy.current = false }) } else setDraft({ value })
  }
  const commit = async (refocus: boolean) => {
    if (!draft || busy.current) return
    busy.current = true
    const ok = await save(draft.value)
    busy.current = false
    if (ok) { setDraft(undefined); if (refocus) td.current?.focus() } else td.current?.querySelector<HTMLElement>('input,select,textarea')?.focus()
  }
  const move = (dx: number, dy: number) => {
    const row = td.current!.parentElement as HTMLTableRowElement
    const next = (dy ? row.parentElement!.children[[...row.parentElement!.children].indexOf(row) + dy] : row)?.children[td.current!.cellIndex + dx]
    if (next?.classList.contains('cell')) (next as HTMLElement).focus()
  }
  const onKey = (e: KeyboardEvent) => {
    if (e.nativeEvent.isComposing) return // 日本語入力の確定キーで保存しない
    if (draft) {
      if (e.key === 'Escape') { e.stopPropagation(); setDraft(undefined); td.current?.focus() }
      if (e.key === 'Enter' && !(field.type === 'longtext' && !e.ctrlKey && !e.metaKey)) { e.preventDefault(); void commit(true) }
      return
    }
    const d = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] }[e.key]
    if (d) { e.preventDefault(); move(d[0]!, d[1]!) }
    if (e.key === 'Enter' || e.key === 'F2' || (e.key === ' ' && field.type === 'boolean')) { e.preventDefault(); begin() }
  }
  return (
    <td ref={td} tabIndex={0} style={pin.style} aria-readonly={computed || undefined} className={`cell ${pin.className} ${computed ? 'computed' : ''} ${isNumeric(asValue(field).type) ? 'num' : ''} ${draft ? 'editing' : ''} ${rec.changed?.includes(field.id) ? 'changed' : ''}`} onKeyDown={onKey}
      onDoubleClick={field.type === 'boolean' ? undefined : begin} onClick={field.type === 'boolean' ? begin : undefined}
      onBlur={e => { if (draft && !e.currentTarget.contains(e.relatedTarget)) void commit(false) }}>
      {draft ? <div className="editor"><FieldInput autoFocus appId={appId} field={field} value={draft.value} refs={refs} onChange={v => setDraft({ value: v })} /></div>
        : <div className="view" onMouseEnter={e => { const el = e.currentTarget; el.title = el.scrollWidth > el.clientWidth ? el.innerText : '' }}><Display field={field} value={value} refs={refs} /></div>}
    </td>
  )
}
