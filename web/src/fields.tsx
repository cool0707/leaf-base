import { createContext, useContext, useEffect, useRef, useState } from 'react'
import { get, type Field, type FieldType, type RecPage, type Value, type Values } from './api'
import { formatNumber, formatText, formatTime, localTime, shift } from './format'
import { split } from './match'
import { BranchContext, dateTime, UserOptions, useUserName } from './ui'

export const typeLabels: Record<FieldType, string> = {
  text: '文字列(1行)', longtext: '文字列(複数行)', integer: '整数', decimal: '小数・金額', boolean: 'チェック',
  date: '日付', datetime: '日時', select: '選択(1つ)', multiselect: '選択(複数)', user: 'ユーザー', relation: '他テーブルの参照', formula: '数式',
}

/** 数式の項目を、計算結果の型の項目とみなす。 */
export const asValue = (f: Field): Field => (f.type === 'formula' ? { ...f, type: f.options.result ?? 'text' } : f)
/** 人が入力しない項目。 */
export const isComputed = (f: Field) => f.type === 'formula' || !!f.options.auto
export const isNumeric = (t: FieldType) => t === 'integer' || t === 'decimal'
export const isSortable = (t: FieldType) => t !== 'multiselect'

export const grouped = (s: string) => {
  const [whole = '', frac] = s.split('.')
  return whole.replace(/\B(?=(\d{3})+$)/g, ',') + (frac === undefined ? '' : '.' + frac)
}

/** 表示形式を適用する。適用できない型なら undefined。 */
export function formatValue(field: Field, value: string) {
  const { type, options: { format } } = asValue(field)
  if (!format) return undefined
  switch (type) {
    case 'integer': case 'decimal': return formatNumber(value, format)
    case 'date': return formatTime(value, format)
    case 'datetime': return formatTime(localTime(value), format)
    case 'text': case 'longtext': return formatText(value, format)
    default: return undefined
  }
}

/** 検索中の語。一覧で、一致した部分に印を付けるために使う。 */
export const MatchContext = createContext<string[]>([])

export function Mark({ text }: { text: string }) {
  const terms = useContext(MatchContext)
  if (!terms.length) return <>{text}</>
  return <>{split(text, terms).map((p, i) => (p.hit ? <mark key={i}>{p.text}</mark> : p.text))}</>
}

const removed = '(削除された選択肢)'
export function ChoiceChip({ field, id }: { field: Field; id: string }) {
  const c = field.options.choices?.find(c => c.id === id)
  return <span className={'chip' + (c?.color ? ' c-' + c.color : '')}><Mark text={c?.label ?? removed} /></span>
}

/** 値を、画面に見えるとおりの文字列にする関数を返す。 */
export function useValueText() {
  const userName = useUserName()
  return (original: Field, value: Value, refs: Record<string, string>): string => {
    const field = asValue(original)
    if (field.type === 'boolean') return value ? 'はい' : 'いいえ'
    if (value === null || value === undefined || value === '') return ''
    if (typeof value === 'object' && !Array.isArray(value)) return value.text
    const formatted = formatValue(field, String(value))
    if (formatted) return formatted.text
    const label = (id: string) => field.options.choices?.find(c => c.id === id)?.label ?? removed
    switch (field.type) {
      case 'integer': case 'decimal': return grouped(String(value))
      case 'datetime': return dateTime(String(value))
      case 'select': return label(String(value))
      case 'multiselect': return (value as string[]).map(label).join('、')
      case 'user': return userName(String(value))
      case 'relation': return refs[String(value)] || '(無題)'
      default: return String(value)
    }
  }
}

export function Display({ field: original, value, refs }: { field: Field; value: Value; refs: Record<string, string> }) {
  const field = asValue(original)
  const text = useValueText()
  if (field.type === 'boolean') return <span className="tick" aria-label={value ? 'はい' : 'いいえ'}>{value ? '☑' : '☐'}</span>
  if (value === null || value === undefined || value === '') return null
  if (field.type === 'select') return <ChoiceChip field={field} id={String(value)} />
  if (field.type === 'multiselect' && Array.isArray(value)) return <>{value.map(v => <ChoiceChip field={field} id={v} key={v} />)}</>
  const color = typeof value === 'object' ? undefined : formatValue(field, String(value))?.color
  const shown = <Mark text={text(field, value, refs)} />
  return color ? <span className={'fmt-' + color}>{shown}</span> : shown
}

const toLocalInput = (iso: string) => localTime(iso).slice(0, 16)

/** 新しいレコードに入れておく初期値。 */
export function defaultValues(fields: Field[], userId: string): Values {
  const now = new Date()
  now.setSeconds(0, 0)
  const dynamic: Partial<Record<FieldType, [string, string]>> = { date: ['@today', localTime(now.toISOString()).slice(0, 10)], datetime: ['@now', now.toISOString()], user: ['@me', userId] }
  return Object.fromEntries(fields.flatMap(f => {
    const v = f.options.default
    const d = dynamic[f.type]
    return v === undefined || v === null ? [] : [[f.id, d && d[0] === v ? d[1] : v]]
  }))
}

interface InputProps {
  appId: string; field: Field; value: Value; refs: Record<string, string>
  onChange: (v: Value) => void; autoFocus?: boolean; invalid?: boolean
}

export function FieldInput({ appId, field, value, refs, onChange, autoFocus, invalid }: InputProps) {
  const common = { autoFocus, 'aria-label': field.label, 'aria-invalid': invalid || undefined }
  const text = value === null || value === undefined ? '' : String(value)
  switch (field.type) {
    case 'boolean':
      return <input type="checkbox" {...common} checked={!!value} onChange={e => onChange(e.target.checked)} />
    case 'longtext':
      return <textarea rows={4} {...common} value={text} onChange={e => onChange(e.target.value)} />
    case 'integer': case 'decimal': // 桁落ちを避けるため文字列のまま送る
      return <input {...common} inputMode="decimal" className="num" value={text} onChange={e => {
        const v = e.target.value.replace(/[,\s]/g, '').normalize('NFKC')
        onChange(/^-?\d+(\.\d+)?%$/.test(v) ? shift(v.slice(0, -1), -2) : v) // 10% は 0.1 として扱う
      }} />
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
        <UserOptions selected={text} />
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
