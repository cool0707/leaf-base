import { useEffect, useRef, useState, type ReactNode } from 'react'
import { get, type Field, type FieldValues, type Filter, type Rec, type RecPage, type Value } from './api'
import { asValue, ChoiceChip, Display, isComputed, Mark, useValueText } from './fields'
import type { ListProps } from './list'
import { Pending, useLoad, UserName } from './ui'
import { shownFields, titleField } from './view'

const STEP = 50, MOST = 1000
export const canGroup = (f: Field) => ['select', 'user', 'boolean'].includes(asValue(f).type)

export function CardView(p: ListProps & { empty: ReactNode }) {
  const { object, look, patch } = p
  const groups = object.fields.filter(canGroup)
  const group = groups.find(f => f.id === look.card?.group)
  return <>
    <div className="viewbar"><label className="row"><span className="muted">列に分ける項目</span><select value={group?.id ?? ''} onChange={e => patch({ card: e.target.value ? { group: e.target.value } : undefined })}>
      <option value="">分けない</option>{groups.map(f => <option key={f.id} value={f.id}>{f.label}</option>)}</select></label>
      {group && p.editable && !isComputed(group) && !group.readOnly && <small className="muted">カードを別の列にドラッグすると、「{group.label}」が変わります</small>}</div>
    {group ? <Lanes key={group.id} {...p} group={group} /> : <Wall {...p} />}
  </>
}

/** 分けずに、敷き詰めて並べる。 */
function Wall(p: ListProps & { empty: ReactNode }) {
  const { url, loaded, revision, schema } = p
  const condition = url('records')
  const [more, setMore] = useState({ condition, limit: STEP })
  const limit = more.condition === condition ? more.limit : STEP
  const { data, error } = useLoad(() => get<RecPage>(url('records', { limit: String(limit) })), [condition, limit, revision, schema.version])
  useEffect(() => { if (data) loaded(data.total, data.refs) }, [data, loaded])
  if (!data) return <Pending error={error} />
  return <div className="scroll">
    {error !== undefined && <Pending error={error} />}
    {data.total === 0 ? <div className="empty">{p.empty}</div> : <div className="wall">{data.records.map(r => <Card key={r.id} {...p} rec={r} refs={data.refs} />)}</div>}
    <More shown={data.records.length} total={data.total} onMore={() => setMore({ condition, limit: limit + STEP })} />
  </div>
}

function More({ shown, total, onMore }: { shown: number; total: number; onMore: () => void }) {
  return <div className="more"><small className="muted">{total.toLocaleString()}件{shown < total && `中 ${shown.toLocaleString()}件`}</small>
    {shown < total && (shown < MOST ? <button onClick={onMore}>さらに表示</button> : <small className="muted">続きは、条件で絞り込んで表示してください</small>)}</div>
}

function Lanes(p: ListProps & { group: Field }) {
  const { object, url, loaded, revision, group, schema, look, save, editable } = p
  const condition = url('records')
  const [moved, setMoved] = useState(0)
  const { data, error } = useLoad(async () => {
    const [all, found] = await Promise.all([get<RecPage>(url('records', { limit: '1' })), get<FieldValues>(url(`values/${group.id}`))])
    return { total: all.total, found }
  }, [condition, revision, moved, schema.version])
  useEffect(() => { if (data) loaded(data.total, {}) }, [data, loaded])
  const drag = useRef<{ rec: Rec; from: Value }>(undefined)
  const [over, setOver] = useState<string>()
  const show = useValueText()
  if (!data) return <Pending error={error} />
  const f = asValue(group)
  const counts = new Map(data.found.values.map(x => [f.type === 'boolean' ? !!x.value : x.value ?? null, x.count]))
  // 選択肢は、カードがなくても移す先として出す。ユーザーは、使われている人だけにする
  const lanes: Value[] = f.type === 'boolean' ? [true, false] : f.type === 'select' ? [null, ...(f.options.choices ?? []).map(c => c.id)] : [null, ...data.found.values.filter(x => x.value !== null).map(x => x.value)]
  const movable = editable && !isComputed(group) && !group.readOnly
  const drop = async (to: Value) => {
    const d = drag.current
    drag.current = undefined; setOver(undefined)
    if (d && d.from !== to && await save(d.rec, { [group.id]: to })) setMoved(n => n + 1)
  }
  return <div className="lanes">{lanes.filter(v => v !== null || counts.get(null) || (movable && !group.required)).map(v => {
    const key = String(v)
    const filters: Filter[] = [...look.filters, f.type === 'boolean' ? { field: group.id, op: 'eq', value: !!v } : v === null ? { field: group.id, op: 'empty' } : { field: group.id, op: 'eq', value: v }]
    return <section key={key} className={'lane' + (over === key ? ' over' : '')} aria-label={v === null ? '(空)' : show(f, v, {})}
      onDragOver={e => { if (movable && drag.current) { e.preventDefault(); if (over !== key) setOver(key) } }} onDragLeave={e => { if (!e.currentTarget.contains(e.relatedTarget as globalThis.Node | null)) setOver(undefined) }}
      onDrop={e => { e.preventDefault(); void drop(v) }}>
      <header className="row between">{v === null ? <span className="muted">(空)</span> : f.type === 'select' ? <ChoiceChip field={f} id={String(v)} /> : <strong>{f.type === 'user' ? <UserName id={String(v)} /> : show(f, v, {})}</strong>}<small className="muted">{(counts.get(v as string | null | boolean) ?? 0).toLocaleString()}</small></header>
      <Lane {...p} condition={condition} filters={filters} reload={moved} onDrag={movable ? rec => { drag.current = { rec, from: v } } : undefined} skip={object.fields.find(x => x.id === group.id)} />
    </section>
  })}</div>
}

function Lane(p: ListProps & { condition: string; filters: Filter[]; reload: number; onDrag?: (r: Rec) => void; skip?: Field }) {
  const { url, condition, filters, revision, reload, schema } = p
  const [more, setMore] = useState({ condition, limit: STEP })
  const limit = more.condition === condition ? more.limit : STEP
  const { data, error } = useLoad(() => get<RecPage>(url('records', { limit: String(limit) }, filters)), [condition, limit, revision, reload, schema.version])
  if (!data) return <Pending error={error} />
  return <div className="lane-body">
    {error !== undefined && <Pending error={error} />}
    {data.records.map(r => <Card key={r.id} {...p} rec={r} refs={data.refs} />)}
    {data.records.length < data.total && <More shown={data.records.length} total={data.total} onMore={() => setMore({ condition, limit: limit + STEP })} />}
  </div>
}

function Card({ object, look, rec: r, refs, recordId, open, onDrag, skip }: ListProps & { rec: Rec; refs: Record<string, string>; onDrag?: (r: Rec) => void; skip?: Field }) {
  const chosen = shownFields(object, look).filter(f => f !== titleField(object) && f !== skip)
  // 表示項目を選んでいなければ、値のある項目を6つまで出す
  const filled = (f: Field) => { const v = r.values[f.id]; return v !== null && v !== undefined && v !== '' && !(Array.isArray(v) && !v.length) }
  const fields = look.columns.length ? chosen : chosen.filter(filled).slice(0, 6)
  return <article className={`record-card ${r.id === recordId ? 'current' : ''} ${r.action ? 'row-' + r.action.toLowerCase() : ''}`} draggable={!!onDrag && r.action !== 'DELETE'} onClick={() => { if (!getSelection()?.toString()) open(r.id) }}
    onDragStart={e => { e.dataTransfer.effectAllowed = 'move'; e.dataTransfer.setData('text/plain', r.title); onDrag?.(r) }}>
    <button className="link name" onClick={e => { e.stopPropagation(); open(r.id) }}><Mark text={r.title || '(無題)'} /></button>
    {fields.length > 0 && <dl>{fields.map(f => <div key={f.id} className={r.changed?.includes(f.id) ? 'changed' : ''}><dt>{f.label}</dt><dd><Display field={f} value={r.values[f.id]} refs={refs} /></dd></div>)}</dl>}
  </article>
}
