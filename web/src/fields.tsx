import { useContext, useEffect, useRef, useState } from 'react'
import { get, type Field, type FieldType, type RecPage, type Value } from './api'
import { BranchContext, dateTime, useSession, useUserName } from './ui'

export const typeLabels: Record<FieldType, string> = {
  text: '文字列(1行)', longtext: '文字列(複数行)', integer: '整数', decimal: '小数・金額', boolean: 'チェック',
  date: '日付', datetime: '日時', select: '選択(1つ)', multiselect: '選択(複数)', user: 'ユーザー', relation: '他テーブルの参照',
}

export const isNumeric = (t: FieldType) => t === 'integer' || t === 'decimal'
export const isSortable = (t: FieldType) => t !== 'user' && t !== 'relation' && t !== 'multiselect'

const grouped = (s: string) => {
  const [whole = '', frac] = s.split('.')
  return whole.replace(/\B(?=(\d{3})+$)/g, ',') + (frac === undefined ? '' : '.' + frac)
}

export function Display({ field, value, refs }: { field: Field; value: Value; refs: Record<string, string> }) {
  const userName = useUserName()
  if (value && typeof value === 'object' && !Array.isArray(value)) return <>{value.text}</>
  if (field.type === 'boolean') return <span aria-label={value ? 'はい' : 'いいえ'}>{value ? '☑' : '☐'}</span>
  if (value === null || value === undefined || value === '') return null
  const label = (id: string) => field.options.choices?.find(c => c.id === id)?.label ?? '(削除された選択肢)'
  switch (field.type) {
    case 'integer': case 'decimal': return <>{grouped(String(value))}</>
    case 'datetime': return <>{dateTime(String(value))}</>
    case 'select': return <span className="chip">{label(String(value))}</span>
    case 'multiselect': return <>{(value as string[]).map(v => <span className="chip" key={v}>{label(v)}</span>)}</>
    case 'user': return <>{userName(String(value))}</>
    case 'relation': return <>{refs[String(value)] || '(無題)'}</>
    default: return <>{String(value)}</>
  }
}

const pad = (n: number) => String(n).padStart(2, '0')
const toLocalInput = (iso: string) => {
  const d = new Date(iso)
  return `${String(d.getFullYear()).padStart(4, '0')}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
}

interface InputProps {
  appId: string; field: Field; value: Value; refs: Record<string, string>
  onChange: (v: Value) => void; autoFocus?: boolean; invalid?: boolean
}

export function FieldInput({ appId, field, value, refs, onChange, autoFocus, invalid }: InputProps) {
  const { users } = useSession()
  const common = { autoFocus, 'aria-label': field.label, 'aria-invalid': invalid || undefined }
  const text = value === null || value === undefined ? '' : String(value)
  switch (field.type) {
    case 'boolean':
      return <input type="checkbox" {...common} checked={!!value} onChange={e => onChange(e.target.checked)} />
    case 'longtext':
      return <textarea rows={4} {...common} value={text} onChange={e => onChange(e.target.value)} />
    case 'integer': case 'decimal': // 桁落ちを避けるため文字列のまま送る
      return <input {...common} inputMode="decimal" className="num" value={text} onChange={e => onChange(e.target.value.replace(/[,\s]/g, '').normalize('NFKC'))} />
    case 'date':
      return <input type="date" max="9999-12-31" {...common} value={text} onChange={e => onChange(e.target.value)} />
    case 'datetime':
      return <input type="datetime-local" max="9999-12-31T23:59" {...common} value={text && toLocalInput(text)}
        onChange={e => onChange(e.target.value && new Date(e.target.value).toISOString())} />
    case 'select':
      return <select {...common} value={text} onChange={e => onChange(e.target.value || null)}>
        <option value=""></option>{field.options.choices?.map(c => <option key={c.id} value={c.id}>{c.label}</option>)}
      </select>
    case 'multiselect': {
      const picked = Array.isArray(value) ? value : []
      return <span className="checks" role="group" aria-label={field.label}>{field.options.choices?.map((c, i) =>
        <label key={c.id}><input type="checkbox" autoFocus={autoFocus && i === 0} checked={picked.includes(c.id)}
          onChange={e => onChange(e.target.checked ? [...picked, c.id] : picked.filter(v => v !== c.id))} />{c.label}</label>)}</span>
    }
    case 'user':
      return <select {...common} value={text} onChange={e => onChange(e.target.value || null)}>
        <option value=""></option>
        {users.filter(u => u.active || u.id === text).map(u => <option key={u.id} value={u.id}>{u.displayName}{u.active ? '' : '(無効)'}</option>)}
      </select>
    case 'relation':
      return <RelationInput {...{ appId, field, value, refs, onChange, autoFocus, invalid }} />
    default:
      return <input {...common} value={text} onChange={e => onChange(e.target.value)} />
  }
}

function RelationInput({ appId, field, value, refs, onChange, autoFocus, invalid }: InputProps) {
  const [open, setOpen] = useState(!!autoFocus)
  const input = useRef<HTMLInputElement>(null)
  const ctx = useContext(BranchContext)
  const branch = ctx?.objectId === field.options.targetObjectId ? `&branch=${ctx?.branchId}` : ''
  const [query, setQuery] = useState('')
  const [hits, setHits] = useState<{ id: string; title: string }[]>([])
  const [picked, setPicked] = useState<{ id: string; title: string }>()
  const [failed, setFailed] = useState(false)
  const current = !value ? '' : picked?.id === value ? picked.title : refs[String(value)] || '(無題)'

  useEffect(() => {
    if (!open) return
    let live = true
    const timer = setTimeout(async () => {
      try {
        const page = await get<RecPage>(`/apps/${appId}/objects/${field.options.targetObjectId}/records?limit=20${branch}&q=${encodeURIComponent(query)}`)
        if (live) { setHits(page.records.filter(r => r.action !== 'DELETE').map(r => ({ id: r.id, title: r.title || '(無題)' }))); setFailed(false) }
      } catch { if (live) setFailed(true) }
    }, 200)
    return () => { live = false; clearTimeout(timer) }
  }, [open, query, appId, field.options.targetObjectId, branch])

  const pick = (h?: { id: string; title: string }) => { setPicked(h); onChange(h?.id ?? null); setOpen(false); setQuery(''); input.current?.focus() }
  return (
    <span className="combo" onBlur={e => { if (!e.currentTarget.contains(e.relatedTarget)) { setOpen(false); setQuery('') } }}>
      <input ref={input} role="combobox" aria-expanded={open} aria-label={field.label} aria-invalid={invalid || undefined} autoFocus={autoFocus}
        placeholder="検索して選択" value={open ? query : current}
        onClick={() => setOpen(true)} onChange={e => { setQuery(e.target.value); setOpen(true) }}
        onKeyDown={e => {
          if (e.nativeEvent.isComposing) return
          if (e.key === 'ArrowDown') { e.preventDefault(); setOpen(true) }
          if (e.key === 'Enter' && open && query && hits[0]) { e.preventDefault(); e.stopPropagation(); pick(hits[0]) }
        }} />
      {open && <span className="options" role="listbox"
        onMouseDown={e => e.preventDefault() /* 入力欄のフォーカスを保つ */} onKeyDown={e => { if (e.key === 'Enter') e.stopPropagation() }}>
        {value && <button type="button" onClick={() => pick()}>選択を解除</button>}
        {hits.map(h => <button type="button" role="option" aria-selected={h.id === value} key={h.id} onClick={() => pick(h)}>{h.title}</button>)}
        {failed ? <small className="err">検索できませんでした</small> : hits.length === 0 && <small className="muted">該当なし</small>}
      </span>}
    </span>
  )
}

/** 検証前の入力値を API に送る形にそろえる。 */
export const normalize = (v: Value): Value => (v === '' || v === undefined || (Array.isArray(v) && v.length === 0) ? null : v)
export const same = (a: Value, b: Value) => JSON.stringify(normalize(a)) === JSON.stringify(normalize(b))
