import { useEffect, useRef, useState } from 'react'
import { type Field, type FieldValues, type Filter, type Obj, type Value } from './api'
import { asValue, ChoiceChip, FieldInput, isNumeric, normalize, useValueText } from './fields'
import { Icon } from './icons'
import { Pending, useLoad, UserName } from './ui'

const opLabels: Record<string, string> = {
  contains: 'を含む', starts: 'で始まる', eq: 'と等しい', ne: 'と異なる', gt: 'より大きい', gte: '以上', lt: 'より小さい', lte: '以下', empty: 'が空', not_empty: 'が空でない', in: 'のいずれか',
}
const dateLabels: Record<string, string> = { gt: 'より後', gte: '以降', lt: 'より前', lte: '以前' }
const opsFor = (f: Field): string[] => {
  switch (asValue(f).type) {
    case 'text': case 'longtext': return ['contains', 'starts', 'eq', 'ne', 'in', 'empty', 'not_empty']
    case 'integer': case 'decimal': case 'date': return ['eq', 'ne', 'gte', 'lte', 'gt', 'lt', 'in', 'empty', 'not_empty']
    case 'datetime': return ['gte', 'lt', 'empty', 'not_empty']
    case 'multiselect': return ['contains', 'in', 'eq', 'empty', 'not_empty']
    case 'boolean': return ['eq']
    default: return ['eq', 'ne', 'in', 'empty', 'not_empty']
  }
}
const opLabel = (f: Field, op: string) => {
  const { type } = asValue(f)
  return (type === 'date' || type === 'datetime') && dateLabels[op] || (type === 'multiselect' && op === 'eq' ? 'と一致' : opLabels[op] ?? op)
}
const needsValue = (op: string) => op !== 'empty' && op !== 'not_empty'
const complete = (f: Filter) => !needsValue(f.op) || (f.value !== null && f.value !== undefined && f.value !== '' && !(Array.isArray(f.value) && !f.value.length))
/** 項目の型を変えたあとなど、いまは使えない条件を除くために使う。 */
export const usable = (object: Obj, f: Filter) => {
  const field = object.fields.find(x => x.id === f.field)
  return !!field && opsFor(field).includes(f.op) && (f.op !== 'in' || Array.isArray(f.value))
}

export type LoadValues = (field: Field, contains: string) => Promise<FieldValues>

/** 値の一覧から選ぶ。件数も出す。 */
export function ValueList({ field, value, load, onChange, refresh }: { field: Field; value: (string | null)[]; load: LoadValues; onChange: (v: (string | null)[]) => void; refresh: string }) {
  const [text, setText] = useState('')
  const [contains, setContains] = useState('')
  useEffect(() => { const t = setTimeout(() => setContains(text), 250); return () => clearTimeout(t) }, [text])
  const { data, error } = useLoad(() => load(field, contains), [field.id, contains, refresh])
  const show = useValueText()
  const f = asValue(field)
  const key = (v: Value) => (v === null || v === undefined ? null : String(v))
  const toggle = (v: string | null, on: boolean) => onChange(on ? [...value, v] : value.filter(x => x !== v))
  const name = (v: string | null, refs: Record<string, string>) => (v === null ? '(空)' : show(f.type === 'multiselect' ? { ...f, type: 'select' } : f, v, refs))
  return <div className="values">
    <input type="search" placeholder="値を検索" aria-label={`${field.label}の値を検索`} value={text} onChange={e => setText(e.target.value)} />
    {!data ? <Pending error={error} /> : <>
      <div className="list">{data.values.map(x => {
        const v = key(x.value)
        return <label key={v ?? '\0'} className="check"><input type="checkbox" checked={value.includes(v)} onChange={e => toggle(v, e.target.checked)} />
          <span className="grow">{v !== null && (f.type === 'select' || f.type === 'multiselect') ? <ChoiceChip field={f} id={v} /> : v !== null && f.type === 'user' ? <UserName id={v} /> : name(v, data.refs)}</span><small className="muted">{x.count.toLocaleString()}</small></label>
      })}
        {!contains && value.filter(v => !data.values.some(x => key(x.value) === v)).map(v => <label key={v ?? '\0'} className="check"><input type="checkbox" checked onChange={() => toggle(v, false)} /><span className="grow">{name(v, data.refs)}</span>{!data.more && <small className="muted">0</small>}</label>)}
        {data.values.length === 0 && <small className="muted">該当なし</small>}</div>
      {data.more && <small className="muted">先頭の{data.values.length}件です。検索して絞り込めます</small>}
    </>}
  </div>
}

/** 列の見出しのメニューから、その項目だけを絞り込む。 */
export function ColumnFilter({ appId, field, filters, refs, load, onChange }: { appId: string; field: Field; filters: Filter[]; refs: Record<string, string>; load: LoadValues; onChange: (f: Filter[]) => void }) {
  const f = asValue(field)
  const mine = (op: string) => filters.find(x => x.field === field.id && x.op === op)
  const set = (op: string, value: Filter['value']) => {
    const next = { field: field.id, op, value }
    const i = filters.findIndex(x => x.field === field.id && x.op === op)
    onChange(!complete(next) ? filters.filter((_, j) => j !== i) : i < 0 ? [...filters, next] : filters.map((x, j) => (j === i ? next : x)))
  }
  const ranged = isNumeric(f.type) || f.type === 'date' || f.type === 'datetime'
  const upper = f.type === 'datetime' ? 'lt' : 'lte'
  const picked = mine('in')?.value
  return <div className="stack colfilter">
    {f.type === 'boolean' && <div className="row">{([['すべて', undefined], ['はい', true], ['いいえ', false]] as const).map(([label, v]) => <button key={label} aria-pressed={mine('eq')?.value === v} onClick={() => set('eq', v)}>{label}</button>)}</div>}
    {(f.type === 'text' || f.type === 'longtext') && <Delayed key={String(mine('contains')?.value ?? '')} appId={appId} field={{ ...f, type: 'text', label: f.label + 'に含まれる文字' }} refs={refs} placeholder="を含む" value={mine('contains')?.value as Value} onChange={v => set('contains', v)} />}
    {ranged && <div className="row range"><Delayed key={'a' + String(mine('gte')?.value ?? '')} appId={appId} field={{ ...f, label: f.label + 'の下限' }} refs={refs} value={mine('gte')?.value as Value} onChange={v => set('gte', v)} />〜
      <Delayed key={'b' + String(mine(upper)?.value ?? '')} appId={appId} field={{ ...f, label: f.label + 'の上限' }} refs={refs} value={mine(upper)?.value as Value} onChange={v => set(upper, v)} /></div>}
    {f.type !== 'boolean' && f.type !== 'datetime' && <ValueList field={field} value={Array.isArray(picked) ? picked : []} onChange={v => set('in', v)} load={load}
      refresh={JSON.stringify(filters.filter(x => !(x.field === field.id && x.op === 'in')))} />}
    {filters.some(x => x.field === field.id) && <button onClick={() => onChange(filters.filter(x => x.field !== field.id))}>この項目の条件を解除</button>}
  </div>
}

/** 入力し終わった(確定キーを押した、別の場所に移った)ときに伝える入力欄。 */
function Delayed({ appId, field, value, refs, placeholder, onChange }: { appId: string; field: Field; value: Value; refs: Record<string, string>; placeholder?: string; onChange: (v: Value) => void }) {
  const [draft, setDraft] = useState(value)
  const commit = () => { if (normalize(draft) !== normalize(value)) onChange(normalize(draft)) }
  return <span className="delayed" onBlur={commit} onKeyDown={e => { if (e.key === 'Enter' && !e.nativeEvent.isComposing) commit() }}>
    <FieldInput appId={appId} field={field} value={draft} refs={refs} onChange={setDraft} />{placeholder && <small className="muted">{placeholder}</small>}</span>
}

export function FilterPanel({ appId, object, refs, value, load, onChange, onClose }: { appId: string; object: Obj; refs: Record<string, string>; value: Filter[]; load: LoadValues; onChange: (f: Filter[]) => void; onClose: () => void }) {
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
  const initial = (f: Field, op = opsFor(f)[0]!): Filter => ({ field: f.id, op, value: op === 'in' ? [] : asValue(f).type === 'boolean' ? true : null })
  const set = (i: number, f: Filter) => setRows(rows.map((r, j) => (j === i ? f : r)))
  return (
    <section className="panel filters" aria-label="検索条件">
      <header className="row between"><h2>検索条件</h2><button className="icon" aria-label="検索条件を閉じる" onClick={onClose}><Icon name="close" /></button></header>
      <div className="conditions">
        {rows.map((r, i) => {
          const f = object.fields.find(x => x.id === r.field)
          if (!f) return null
          // 複数選択の「を含む」は1つの選択肢を選ぶ
          const input: Field = f.type === 'multiselect' && r.op === 'contains' ? { ...f, type: 'select' } : asValue(f)
          return <div className="condition-card" key={i}>
            <div className="row"><select aria-label="項目" className="strong" value={r.field} onChange={e => set(i, initial(object.fields.find(x => x.id === e.target.value)!))}>{object.fields.map(x => <option key={x.id} value={x.id}>{x.label}</option>)}</select>
              <select aria-label="条件" value={r.op} onChange={e => {
                const op = e.target.value, list = op === 'in', was = Array.isArray(r.value)
                set(i, { ...r, op, value: list !== (r.op === 'in') ? (list && typeof r.value === 'string' && r.value ? [r.value] : list ? [] : null) : was && f.type === 'multiselect' && op === 'contains' ? null : r.value })
              }}>{opsFor(f).map(o => <option key={o} value={o}>{opLabel(f, o)}</option>)}</select>
              <button className="icon" aria-label="条件を削除" onClick={() => setRows(rows.filter((_, j) => j !== i))}><Icon name="close" /></button></div>
            {r.op === 'in' ? <ValueList field={f} value={Array.isArray(r.value) ? r.value : []} load={load} onChange={v => set(i, { ...r, value: v })} refresh="" />
              : needsValue(r.op) && <div className="row">{f.type === 'user' && r.value === '@me' ? <span className="chip">自分</span>
                : asValue(f).type === 'boolean' ? <select aria-label={f.label} value={String(!!r.value)} onChange={e => set(i, { ...r, value: e.target.value === 'true' })}><option value="true">はい</option><option value="false">いいえ</option></select>
                : <FieldInput key={r.field + r.op} appId={appId} field={input} value={r.value as Value} refs={refs} onChange={v => set(i, { ...r, value: v })} />}
                {f.type === 'user' && <button onClick={() => set(i, { ...r, value: r.value === '@me' ? null : '@me' })}>{r.value === '@me' ? 'ユーザーを選ぶ' : '自分'}</button>}</div>}
          </div>
        })}
        <button className="add" disabled={!object.fields.length} onClick={() => setRows([...rows, initial(object.fields[0]!)])}>+ 条件を追加</button>
      </div>
      {rows.length > 1 && <small className="muted">すべての条件を満たすレコードを表示します</small>}
    </section>
  )
}

/** 適用中の条件を並べる。✕ で1つずつ外せる。 */
export function FilterChips({ object, filters, search, refs, onChange, clearSearch, edit }: { object: Obj; filters: Filter[]; search: string; refs: Record<string, string>; onChange: (f: Filter[]) => void; clearSearch: () => void; edit: () => void }) {
  const show = useValueText()
  if (!filters.length && !search) return null
  const text = (r: Filter, f: Field) => {
    const v = asValue(f)
    const one = v.type === 'multiselect' ? { ...v, type: 'select' as const } : v
    const name = (x: Value) => (x === null || x === undefined ? '(空)' : f.type === 'user' && x === '@me' ? '自分' : show(one, x, refs))
    if (!needsValue(r.op)) return opLabel(f, r.op)
    if (Array.isArray(r.value)) return r.value.slice(0, 3).map(name).join('、') + (r.value.length > 3 ? ` ほか${r.value.length - 3}件` : '') + (r.op === 'eq' ? ' と一致' : '')
    return v.type === 'boolean' || (r.op === 'eq' && v.type !== 'text' && v.type !== 'longtext') ? name(r.value) : `${name(r.value)} ${opLabel(f, r.op)}`
  }
  return <div className="active-filters">
    {search && <span className="tag"><b>検索</b>{search}<button className="icon" aria-label="検索を解除" onClick={clearSearch}><Icon name="close" /></button></span>}
    {filters.map((r, i) => {
      const f = object.fields.find(x => x.id === r.field)
      return f && <span className="tag" key={i}><button className="link" onClick={edit}><b>{f.label}</b>{text(r, f)}</button>
        <button className="icon" aria-label={`${f.label}の条件を解除`} onClick={() => onChange(filters.filter((_, j) => j !== i))}><Icon name="close" /></button></span>
    })}
    <button className="link clear" onClick={() => { onChange([]); clearSearch() }}>すべて解除</button>
  </div>
}
