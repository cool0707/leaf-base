import { useEffect, useRef, useState, type KeyboardEvent } from 'react'
import { ApiError, call, get, type AppInfo, type Branch, type Field, type Filter, type Obj, type Rec, type RecPage, type Schema, type Sort, type Value, type View } from './api'
import { publish, Slot } from './extensions'
import { asValue, Display, FieldInput, isComputed, isNumeric, isSortable, normalize, same } from './fields'
import { BulkEdit } from './Branches'
import { RecordPanel } from './RecordPanel'
import { Form, go, Labeled, Modal, Pending, toast, toastError, useLoad, isDev } from './ui'

const PAGE = 50

interface Props {
  app: AppInfo; object: Obj; schema: Schema; recordId?: string; reloadSchema: () => Promise<void>
  branch?: Branch; onChanged?: () => void // データブランチを表示するとき
}

export function Grid({ app, object, schema, recordId, reloadSchema, branch, onChanged }: Props) {
  const editable = !object.readOnly && (branch ? app.canDraft && branch.status === 'draft' : app.canWrite)
  const [viewId, setViewId] = useState('')
  const [filters, setFilters] = useState<Filter[]>([])
  const [sort, setSort] = useState<Sort[]>([])
  const [columns, setColumns] = useState<string[]>([])
  const [text, setText] = useState('')
  const [search, setSearch] = useState('')
  const [offset, setOffset] = useState(0)
  const [panel, setPanel] = useState<'filter' | 'columns' | 'view' | 'bulk'>()
  useEffect(() => { const t = setTimeout(() => { setSearch(text); setOffset(0) }, 300); return () => clearTimeout(t) }, [text])
  useEffect(() => { void publish('list.show', { appId: app.id, object }) }, [app.id, object])

  const base = `/apps/${app.id}/objects/${object.id}/records`
  const query = new URLSearchParams({ limit: String(PAGE), offset: String(offset), q: search, filter: JSON.stringify(filters), sort: JSON.stringify(sort), ...(branch && { branch: branch.id }) })
  const { data, error, reload, setData } = useLoad(() => get<RecPage>(`${base}?${query}`), [base, query.toString(), schema.version])
  const changed = () => { void reload(); onChanged?.() }
  // 最後のページの全件が消えたら前のページに戻る
  useEffect(() => { if (data && offset > 0 && offset >= data.total) setOffset(Math.max(0, Math.ceil(data.total / PAGE) - 1) * PAGE) }, [data, offset])

  const applyView = (v?: View) => {
    setViewId(v?.id ?? ''); setFilters(v?.config.filters ?? []); setSort(v?.config.sort ?? []); setColumns(v?.config.columns ?? []); setOffset(0)
  }
  const shown = columns.length ? columns.flatMap(id => object.fields.find(f => f.id === id) ?? []) : object.fields
  const toggleSort = (id: string) => {
    const cur = sort[0]?.field === id ? sort[0] : undefined
    setSort(!cur ? [{ field: id }] : !cur.desc ? [{ field: id, desc: true }] : []); setOffset(0)
  }
  const open = (id?: string) => go(`/apps/${app.id}/${object.id}${branch && id !== 'settings' ? '~' + branch.id : ''}${id ? '/' + id : ''}`)

  const saveCell = async (rec: Rec, field: Field, value: Value): Promise<boolean> => {
    if (same(rec.values[field.id], value)) return true
    try {
      const values = { [field.id]: normalize(value) }
      const { errors } = await publish('record.beforeSave', { appId: app.id, object, record: rec, values, errors: {} })
      if (Object.keys(errors).length) throw new ApiError('invalid', '', errors)
      const page = await call<RecPage>('PATCH', `${base}/${rec.id}${branch ? '?branch=' + branch.id : ''}`, { version: rec.version, values })
      setData(d => d && { ...d, records: d.records.map(r => (r.id === rec.id ? page.records[0]! : r)), refs: { ...d.refs, ...page.refs } })
      void publish('record.afterSave', { appId: app.id, object, recordId: rec.id })
      onChanged?.()
      return true
    } catch (e) {
      toastError(e)
      if (e instanceof ApiError && e.code === 'conflict') { void reload(); return true }
      return false
    }
  }

  return (
    <>
      <div className="toolbar">
        <h1>{object.label}</h1>
        <select aria-label="ビュー" value={viewId} onChange={e => applyView(object.views.find(v => v.id === e.target.value))}>
          <option value="">すべて</option>{object.views.map(v => <option key={v.id} value={v.id}>{v.name}</option>)}
        </select>
        <button aria-pressed={panel === 'filter'} onClick={() => setPanel(panel === 'filter' ? undefined : 'filter')}>絞り込み{filters.length > 0 && <b className="badge">{filters.length}</b>}</button>
        <button aria-pressed={panel === 'columns'} onClick={() => setPanel(panel === 'columns' ? undefined : 'columns')}>表示項目</button>
        {app.canManage && <button onClick={() => setPanel('view')}>ビューを保存</button>}
        <input type="search" placeholder="検索" aria-label="検索" value={text} onChange={e => setText(e.target.value)} />
        <span className="grow" />
        <Slot name="list.actions" ctx={{ appId: app.id, object }} />
        {!branch && !isDev(app.id) && <button onClick={() => open('branches')}>ブランチ</button>}
        {!branch && app.canManage && <button onClick={() => open('settings')}>項目の設定</button>}
        {branch && editable && object.fields.length > 0 && <button disabled={!data?.total} onClick={() => setPanel('bulk')}>一括編集</button>}
        {editable && object.fields.length > 0 && <button className="primary" onClick={() => open('new')}>+ 新規</button>}
      </div>
      {panel === 'filter' && <FilterPanel appId={app.id} object={object} refs={data?.refs ?? {}} value={filters} onChange={f => { setFilters(f); setOffset(0) }} />}
      {panel === 'columns' && <div className="panel checks">{object.fields.map(f => <label key={f.id}><input type="checkbox" checked={shown.includes(f)}
        onChange={e => setColumns(object.fields.filter(x => (x === f ? e.target.checked : shown.includes(x))).map(x => x.id))} />{f.label}</label>)}</div>}
      {panel === 'view' && <ViewModal appId={app.id} object={object} view={object.views.find(v => v.id === viewId)} config={{ columns, filters, sort }}
        onClose={() => setPanel(undefined)} done={async id => { await reloadSchema(); setViewId(id); if (!id) applyView(); setPanel(undefined) }} />}
      {panel === 'bulk' && branch && data && <BulkEdit url={`/apps/${app.id}/objects/${object.id}/branches/${branch.id}/bulk`} appId={app.id} object={object}
        filters={filters} search={search} total={data.total} onClose={() => setPanel(undefined)} done={changed} />}
      {error !== undefined && <Pending error={error} />}
      {!data ? !error && <Pending /> : <>
        <div className="scroll"><table className="grid">
          <thead><tr><th className="open" />{shown.map(f => {
            const s = sort[0]?.field === f.id ? sort[0] : undefined
            return <th key={f.id} aria-sort={s ? (s.desc ? 'descending' : 'ascending') : undefined} className={isNumeric(asValue(f).type) ? 'num' : ''}>
              {isSortable(asValue(f).type) ? <button onClick={() => toggleSort(f.id)}>{f.label}{s && (s.desc ? ' ▼' : ' ▲')}</button> : f.label}</th>
          })}</tr></thead>
          <tbody>{data.records.map(r => <tr key={r.id} className={`${r.id === recordId ? 'current' : ''} ${r.action ? 'row-' + r.action.toLowerCase() : ''}`}>
            <td className="open"><button className="icon" aria-label={`${r.title || '無題'}の詳細を開く`} onClick={() => open(r.id)}>⤢</button></td>
            {shown.map(f => <Cell key={f.id} appId={app.id} field={f} rec={r} refs={data.refs} editable={editable && r.action !== 'DELETE'} save={v => saveCell(r, f, v)} />)}</tr>)}</tbody>
        </table>
          {data.records.length === 0 && <div className="empty">{object.fields.length === 0 ? <>項目がまだありません。{app.canManage && <a href={`#/apps/${app.id}/${object.id}/settings`}>項目の設定</a>}{app.canManage && 'から追加してください。'}</> : filters.length || search ? '条件に合うレコードがありません' : 'レコードはまだありません'}</div>}
        </div>
        <div className="pager"><span>{data.total.toLocaleString()}件{data.total > 0 && `中 ${offset + 1}〜${Math.min(offset + PAGE, data.total)}`}</span>
          <button disabled={offset === 0} onClick={() => setOffset(offset - PAGE)}>前へ</button>
          <button disabled={offset + PAGE >= data.total} onClick={() => setOffset(offset + PAGE)}>次へ</button></div>
      </>}
      {recordId && <RecordPanel key={recordId} app={app} object={object} schema={schema} recordId={recordId === 'new' ? undefined : recordId}
        branch={branch} editable={editable} onClose={() => open()} onSaved={changed} />}
    </>
  )
}

function Cell({ appId, field, rec, refs, editable, save }: { appId: string; field: Field; rec: Rec; refs: Record<string, string>; editable: boolean; save: (v: Value) => Promise<boolean> }) {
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
    <td ref={td} tabIndex={0} aria-readonly={computed || undefined} className={`cell ${computed ? 'computed' : ''} ${isNumeric(asValue(field).type) ? 'num' : ''} ${draft ? 'editing' : ''} ${rec.changed?.includes(field.id) ? 'changed' : ''}`} onKeyDown={onKey}
      onDoubleClick={field.type === 'boolean' ? undefined : begin} onClick={field.type === 'boolean' ? begin : undefined}
      onBlur={e => { if (draft && !e.currentTarget.contains(e.relatedTarget)) void commit(false) }}>
      {draft ? <div className="editor"><FieldInput autoFocus appId={appId} field={field} value={draft.value} refs={refs} onChange={v => setDraft({ value: v })} /></div>
        : <div className="view"><Display field={field} value={value} refs={refs} /></div>}
    </td>
  )
}

const opLabels: Record<string, string> = {
  contains: 'を含む', starts: 'で始まる', eq: 'と等しい', ne: 'と異なる', gt: 'より大きい', gte: '以上', lt: 'より小さい', lte: '以下', empty: 'が空', not_empty: 'が空でない',
}
const opsFor = (f: Field): string[] => {
  switch (asValue(f).type) {
    case 'text': case 'longtext': return ['contains', 'starts', 'eq', 'ne', 'empty', 'not_empty']
    case 'integer': case 'decimal': case 'date': return ['eq', 'ne', 'gte', 'lte', 'gt', 'lt', 'empty', 'not_empty']
    case 'datetime': return ['gte', 'lt', 'empty', 'not_empty']
    case 'multiselect': return ['contains', 'empty', 'not_empty']
    case 'boolean': return ['eq']
    default: return ['eq', 'ne', 'empty', 'not_empty']
  }
}
const needsValue = (op: string) => op !== 'empty' && op !== 'not_empty'
const complete = (f: Filter) => !needsValue(f.op) || (f.value !== null && f.value !== undefined && f.value !== '')

function FilterPanel({ appId, object, refs, value, onChange }: { appId: string; object: Obj; refs: Record<string, string>; value: Filter[]; onChange: (f: Filter[]) => void }) {
  const [rows, setRows] = useState(value)
  const sent = useRef(JSON.stringify(value))
  useEffect(() => { // ビューの切り替えなど外からの変更だけを取り込む
    if (JSON.stringify(value) !== sent.current) { sent.current = JSON.stringify(value); setRows(value) }
  }, [value])
  useEffect(() => {
    const t = setTimeout(() => {
      const next = rows.filter(complete)
      if (JSON.stringify(next) !== sent.current) { sent.current = JSON.stringify(next); onChange(next) }
    }, 400)
    return () => clearTimeout(t)
  }, [rows, onChange])
  const initial = (f: Field): Filter => ({ field: f.id, op: opsFor(f)[0]!, value: asValue(f).type === 'boolean' ? true : null })
  const set = (i: number, f: Filter) => setRows(rows.map((r, j) => (j === i ? f : r)))
  return (
    <div className="panel">
      {rows.map((r, i) => {
        const f = object.fields.find(x => x.id === r.field)
        if (!f) return null
        // 複数選択の「を含む」は1つの選択肢を選ぶ
        const input: Field = f.type === 'multiselect' ? { ...f, type: 'select' } : asValue(f)
        return <div className="row" key={i}>
          <select aria-label="項目" value={r.field} onChange={e => set(i, initial(object.fields.find(x => x.id === e.target.value)!))}>{object.fields.map(x => <option key={x.id} value={x.id}>{x.label}</option>)}</select>
          {needsValue(r.op) && (f.type === 'user' && r.value === '@me' ? <span className="chip">自分</span>
            : <FieldInput key={r.field} appId={appId} field={input} value={r.value} refs={refs} onChange={v => set(i, { ...r, value: v })} />)}
          {f.type === 'user' && needsValue(r.op) && <button onClick={() => set(i, { ...r, value: r.value === '@me' ? null : '@me' })}>{r.value === '@me' ? 'ユーザーを選ぶ' : '自分'}</button>}
          <select aria-label="条件" value={r.op} onChange={e => set(i, { ...r, op: e.target.value })}>{opsFor(f).map(o => <option key={o} value={o}>{opLabels[o]}</option>)}</select>
          <button className="icon" aria-label="条件を削除" onClick={() => setRows(rows.filter((_, j) => j !== i))}>✕</button>
        </div>
      })}
      <button disabled={!object.fields.length} onClick={() => setRows([...rows, initial(object.fields[0]!)])}>+ 条件を追加</button>
      {rows.length > 1 && <small className="muted"> すべての条件を満たすレコードを表示します</small>}
    </div>
  )
}

function ViewModal({ appId, object, view, config, onClose, done }: { appId: string; object: Obj; view?: View; config: View['config']; onClose: () => void; done: (id: string) => Promise<void> }) {
  const [name, setName] = useState(view?.name ?? '')
  const [overwrite, setOverwrite] = useState(!!view)
  const base = `/apps/${appId}/objects/${object.id}/views`
  return (
    <Modal title="ビューを保存" onClose={onClose}>
      <p className="muted">現在の絞り込み・並べ替え・表示項目に名前を付けて、全員が使えるようにします。</p>
      <Form submit="保存" onSubmit={async () => {
        const { id } = view && overwrite ? await call<{ id: string }>('PUT', `${base}/${view.id}`, { name, config }) : await call<{ id: string }>('POST', base, { name, config })
        await done(id); toast('ビューを保存しました')
      }} extra={view && <button type="button" className="danger" onClick={() => { if (confirm(`ビュー「${view.name}」を削除しますか？`)) call('DELETE', `${base}/${view.id}`).then(() => done(''), toastError) }}>このビューを削除</button>}>
        <Labeled label="ビュー名" required><input required autoFocus value={name} onChange={e => setName(e.target.value)} /></Labeled>
        {view && <label className="check"><input type="checkbox" checked={overwrite} onChange={e => setOverwrite(e.target.checked)} />「{view.name}」を上書きする</label>}
      </Form>
    </Modal>
  )
}
