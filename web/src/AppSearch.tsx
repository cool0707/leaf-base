import { useEffect, useRef, useState } from 'react'
import { get, type SearchGroup } from './api'
import { Mark, MatchContext } from './fields'
import { askSearch } from './Grid'
import { Icon } from './icons'
import { words } from './match'
import { go, message } from './ui'

/** アプリのすべてのテーブルから探す。 */
export function AppSearch({ appId }: { appId: string }) {
  const [text, setText] = useState('')
  const [found, setFound] = useState<{ q: string; groups: SearchGroup[] }>()
  const [error, setError] = useState<unknown>()
  const [open, setOpen] = useState(false)
  const [at, setAt] = useState(-1)
  const box = useRef<HTMLDivElement>(null)
  const q = text.trim()
  useEffect(() => {
    if (!q) { setFound(undefined); setError(undefined); return }
    let live = true
    const t = setTimeout(() => {
      get<SearchGroup[]>(`/apps/${appId}/search?q=${encodeURIComponent(q)}`).then(groups => { if (live) { setFound({ q, groups }); setError(undefined); setAt(-1) } }, e => { if (live) setError(e) })
    }, 250)
    return () => { live = false; clearTimeout(t) }
  }, [q, appId])
  useEffect(() => {
    const outside = (e: PointerEvent) => { if (!box.current?.contains(e.target as Node)) setOpen(false) }
    addEventListener('pointerdown', outside)
    return () => removeEventListener('pointerdown', outside)
  }, [])

  const items = (found?.groups ?? []).flatMap(g => [
    ...g.hits.map(h => ({ key: h.id, run: () => go(`/apps/${appId}/${g.objectId}/${h.id}`) })),
    { key: g.objectId, run: () => { askSearch(g.objectId, found!.q); go(`/apps/${appId}/${g.objectId}`) } },
  ])
  const pick = (i: number) => { items[i]?.run(); setOpen(false); (document.activeElement as HTMLElement | null)?.blur() }
  let n = -1
  const option = (label: React.ReactNode, className = '') => {
    const i = ++n
    return <button type="button" role="option" id={`found-${i}`} key={items[i]!.key} aria-selected={i === at} tabIndex={-1} className={className} onMouseDown={e => e.preventDefault()} onClick={() => pick(i)}>{label}</button>
  }
  return <div className="app-search" ref={box}>
    <Icon name="search" />
    <input type="search" role="combobox" aria-expanded={open && !!q} aria-controls="found" aria-activedescendant={at >= 0 ? `found-${at}` : undefined} placeholder="アプリ全体を検索" aria-label="アプリ全体を検索" value={text}
      onFocus={() => setOpen(true)} onChange={e => { setText(e.target.value); setOpen(true) }}
      onKeyDown={e => {
        if (e.nativeEvent.isComposing) return
        if (e.key === 'Escape') { if (open && q) { e.preventDefault(); setOpen(false) } }
        if ((e.key === 'ArrowDown' || e.key === 'ArrowUp') && items.length) {
          e.preventDefault(); setOpen(true)
          const next = (at + (e.key === 'ArrowDown' ? 1 : at < 0 ? 0 : -1) + items.length) % items.length
          setAt(next)
          document.getElementById(`found-${next}`)?.scrollIntoView({ block: 'nearest' })
        }
        if (e.key === 'Enter' && found?.q === q && items.length) { e.preventDefault(); pick(Math.max(0, at)) }
      }} />
    {open && q && <div className="found" id="found" role="listbox" aria-label="検索結果"><MatchContext value={words(found?.q ?? '')}>
      {error !== undefined ? <p className="err pad">{message(error)}</p> : !found ? <p className="muted pad">検索しています…</p> : found.groups.length === 0 && <p className="muted pad">「{found.q}」に一致するレコードはありません</p>}
      {found?.groups.map(g => <div key={g.objectId} role="group" aria-label={g.label}><strong className="title">{g.label}</strong>
        {g.hits.map(h => option(<><span><Mark text={h.title || '(無題)'} /></span>{h.field && <small className="muted">{h.field}: <Mark text={h.text ?? ''} /></small>}</>))}
        {option(g.more ? 'ほかの結果も一覧で見る' : 'この一覧で見る', 'more-link')}</div>)}
    </MatchContext></div>}
  </div>
}
