import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type ComponentProps, type CSSProperties, type FormEvent, type ReactNode } from 'react'
import { ApiError, type Department, type Me, type Org, type UserRef } from './api'
import { Icon } from './icons'

export interface Session { me: Me; users: UserRef[]; org: Org; refreshUsers: () => void }
export const SessionContext = createContext<Session>(null!)
export const useSession = () => useContext(SessionContext)
export const useUserName = () => {
  const { users } = useSession()
  return (id: string | null | undefined) => users.find(u => u.id === id)?.displayName ?? (id ? '不明なユーザー' : '')
}

/** 部署を、上から順に並べて段の深さと「局 / 部 / 課」の表記を付ける。 */
export function orgTree(org: Org) {
  const out: { d: Department; depth: number; path: string }[] = []
  const at = (d: Department) => org.levels.findIndex(l => l.id === d.levelId)
  const walk = (parentId: string, depth: number, prefix: string) => org.departments.filter(d => d.parentId === parentId)
    .sort((a, b) => at(a) - at(b) || a.name.localeCompare(b.name, 'ja', { numeric: true }))
    .forEach(d => { out.push({ d, depth, path: prefix + d.name }); walk(d.id, depth + 1, prefix + d.name + ' / ') })
  walk('', 0, '')
  return out
}

/** 部署と役職。どちらもなければ空。 */
export function usePosition() {
  const { org } = useSession()
  const paths = useMemo(() => new Map(orgTree(org).map(x => [x.d.id, x.path])), [org])
  return (u: UserRef) => [paths.get(u.departmentId), u.title].filter(Boolean).join(' ')
}

/** 利用者を選ぶ欄の選択肢。同姓同名を見分けられるよう、部署と役職を添える。 */
function UserOptions({ selected }: { selected: string | null | undefined }) {
  const { users } = useSession()
  const position = usePosition()
  return users.filter(u => u.active || u.id === selected).map(u => {
    const p = position(u)
    return <option key={u.id} value={u.id}>{u.displayName}{p && ` — ${p}`}{u.active ? '' : '(無効)'}</option>
  })
}

/** 表示中のデータブランチ。同じテーブルへの参照を選ぶとき、ブランチ内の行も候補に出すために使う。 */
export const BranchContext = createContext<{ objectId: string; branchId: string } | null>(null)

export const message = (e: unknown) => (e instanceof Error ? e.message : String(e))

let pushToast: (text: string, error: boolean) => void = () => {}
export const toast = (text: string) => pushToast(text, false)
export const toastError = (e: unknown) => {
  // 項目ごとの理由があればそちらを優先する
  const details = e instanceof ApiError ? Object.values(e.fields) : []
  pushToast(details.length ? details.join(' / ') : message(e), true)
}

export function Toasts() {
  const [items, setItems] = useState<{ id: number; text: string; error: boolean }[]>([])
  const next = useRef(0)
  useEffect(() => {
    pushToast = (text, error) => {
      const id = next.current++
      setItems(v => [...v.slice(-3), { id, text, error }])
      setTimeout(() => setItems(v => v.filter(t => t.id !== id)), error ? 8000 : 3000)
    }
  }, [])
  return <div className="toasts" role="status">{items.map(t => <div key={t.id} className={t.error ? 'toast error' : 'toast'}>{t.text}</div>)}</div>
}

/** 読み込みを行う。後から始めた読み込みの結果だけを採用する。 */
export function useLoad<T>(fn: () => Promise<T>, deps: unknown[]) {
  const [data, setData] = useState<T>()
  const [error, setError] = useState<unknown>()
  const seq = useRef(0)
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const reload = useCallback(async () => {
    const n = ++seq.current
    try {
      const v = await fn()
      if (n === seq.current) { setData(v); setError(undefined) }
    } catch (e) {
      if (n === seq.current) setError(e)
    }
  }, deps)
  useEffect(() => { void reload(); return () => { seq.current++ } }, [reload])
  return { data, error, reload, setData }
}

export function Pending({ error }: { error?: unknown }) {
  return error ? <p className="notice error" role="alert">{message(error)}</p> : <p className="muted pad">読み込み中…</p>
}

export function Modal({ title, onClose, children, wide }: { title: string; onClose: () => void; children: ReactNode; wide?: boolean }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => { ref.current?.showModal() }, [])
  return (
    <dialog ref={ref} className={wide ? 'modal wide' : 'modal'} aria-label={title}
      onCancel={e => { if (e.target === ref.current) { e.preventDefault(); onClose() } }}>
      <header><h2>{title}</h2><button className="icon" onClick={onClose} aria-label="閉じる">✕</button></header>
      {children}
    </dialog>
  )
}

/** 押したボタンの近くに出す小さな窓。外側を押すか Esc で閉じ、フォーカスをボタンに戻す。 */
export function Popover({ anchor, onClose, label, className = '', children }: { anchor: HTMLElement; onClose: () => void; label: string; className?: string; children: ReactNode }) {
  const ref = useRef<HTMLDivElement>(null)
  const close = useRef(onClose)
  close.current = onClose
  useLayoutEffect(() => { // 画面からはみ出さない位置に置く。中身の大きさが変わったら置き直す
    const el = ref.current!
    const place = () => {
      const a = anchor.getBoundingClientRect(), vh = window.visualViewport?.height ?? innerHeight
      const below = vh - a.bottom - 12, above = a.top - 12
      const up = el.scrollHeight > below && above > below
      el.style.maxHeight = `${Math.max(160, up ? above : below)}px`
      el.style.left = `${Math.max(8, Math.min(a.left, innerWidth - el.offsetWidth - 8))}px`
      el.style.top = `${up ? Math.max(8, a.top - el.offsetHeight - 4) : a.bottom + 4}px`
    }
    place()
    const watch = new ResizeObserver(place)
    watch.observe(el)
    if (!el.contains(document.activeElement)) (el.querySelector<HTMLElement>('[autofocus],button:not(:disabled),input,select') ?? el).focus({ preventScroll: true })
    return () => watch.disconnect()
  }, [anchor])
  useEffect(() => {
    const outside = (e: PointerEvent) => { if (!ref.current?.contains(e.target as Node) && !anchor.contains(e.target as Node)) close.current() }
    const leave = () => close.current()
    // スマホでは、入力欄に触れてキーボードが出るだけでも resize が起きることがある
    const resized = () => { const el = document.activeElement; if (!(el instanceof HTMLInputElement && ref.current?.contains(el))) leave() }
    // 押したボタンが消えてフォーカスが外れたときも、Esc で閉じられるようにする
    const key = (e: globalThis.KeyboardEvent) => { if (e.key === 'Escape' && document.activeElement === document.body) { close.current(); anchor.focus() } }
    addEventListener('keydown', key)
    addEventListener('pointerdown', outside, true)
    addEventListener('hashchange', leave)
    addEventListener('resize', resized)
    return () => { removeEventListener('pointerdown', outside, true); removeEventListener('keydown', key); removeEventListener('hashchange', leave); removeEventListener('resize', resized) }
  }, [anchor])
  return <div ref={ref} tabIndex={-1} role="dialog" aria-label={label} className={'popover ' + className}
    onKeyDown={e => { if (e.key === 'Escape') { e.stopPropagation(); onClose(); anchor.focus() } }}>{children}</div>
}

/** 丸に矢印の「戻る」リンク。行き先の名前は、ホバー・キーボードのフォーカス・長押しのときだけ出す。 */
export function BackLink({ to, label }: { to: string; label: string }) {
  const [held, setHeld] = useState(false)
  const timer = useRef(0)
  const touching = useRef(false)
  const later = (value: boolean, ms: number) => { clearTimeout(timer.current); timer.current = window.setTimeout(() => setHeld(value), ms) }
  useEffect(() => () => clearTimeout(timer.current), [])
  const release = () => { touching.current = false; later(false, held ? 1500 : 0) } // 指を離しても、読めるようにしばらく残す
  return <a className={held ? 'back held' : 'back'} href={'#' + to} aria-label={label} draggable={false}
    onPointerDown={e => { if (e.pointerType !== 'mouse') { touching.current = true; setHeld(false); later(true, 450) } }}
    onPointerUp={release} onPointerCancel={release}
    onContextMenu={e => { if (touching.current) { e.preventDefault(); clearTimeout(timer.current); setHeld(true) } }} // 長押しでブラウザーのメニューを出さない
    onClick={e => { if (held) e.preventDefault() }}><Icon name="left" /><span className="tip" aria-hidden="true">{label}</span></a>
}

/** 送信中の二重送信を防ぎ、失敗を表示するフォーム。 */
export function Form({ onSubmit, submit, children, extra }: { onSubmit: () => Promise<void>; submit: string; children: ReactNode; extra?: ReactNode }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const handle = async (e: FormEvent) => {
    e.preventDefault()
    e.stopPropagation()
    setBusy(true)
    setError(undefined)
    try { await onSubmit() } catch (err) { setError(err) } finally { setBusy(false) }
  }
  return (
    <form onSubmit={handle} className="stack">
      {children}
      {error !== undefined && <p className="notice error" role="alert">{message(error)}</p>}
      <div className="row end">{extra}<button className="primary" disabled={busy}>{submit}</button></div>
    </form>
  )
}

export function Labeled({ label, required, error, hint, children }: { label: string; required?: boolean; error?: string; hint?: string; children: ReactNode }) {
  return (
    <label className="field">
      <span>{label}{required && <em className="req">必須</em>}</span>
      {children}
      {hint && <small className="muted">{hint}</small>}
      {error && <small className="err" role="alert">{error}</small>}
    </label>
  )
}

/** 利用者の丸いアイコン。画像がないか読み込めなければ、名前の頭文字を出す。 */
export function Avatar({ user, color = user.avatarColor }: { user: Pick<UserRef, 'id' | 'displayName'> & Partial<UserRef>; color?: string }) {
  const [broken, setBroken] = useState<string>()
  const file = user.avatarFile
  if (file && file !== broken) return <img className="avatar" src={`/api/avatars/${user.id}/${file}`} alt="" onError={() => setBroken(file)} />
  return <span className={color ? 'avatar colored' : 'avatar'} style={color ? { '--avatar': color } as CSSProperties : undefined} aria-hidden="true"
    data-initial={[...user.displayName.trim()][0]?.toUpperCase() ?? '?'} /> // 名前と一緒にコピーされないよう、文字は CSS で出す
}

/** アイコンを添えた名前。children を渡すと、名前の代わりに表示する。 */
export function UserName({ id, children }: { id: string | null | undefined; children?: ReactNode }) {
  const { users } = useSession()
  const nameOf = useUserName()
  const user = users.find(u => u.id === id)
  return <span className="person">{user && <Avatar user={user} />}{children ?? nameOf(id)}</span>
}

/** 利用者を選ぶ欄。選択肢には画像を出せないので、選んだ人のアイコンだけを欄の中に重ねる。 */
export function UserSelect({ value, empty = '', onChange, ...rest }: { value: string; empty?: string; onChange: (id: string | null) => void } & Omit<ComponentProps<'select'>, 'value' | 'onChange'>) {
  const { users } = useSession()
  const user = users.find(u => u.id === value)
  return <span className={user ? 'user-select picked' : 'user-select'}>{user && <Avatar user={user} />}
    <select {...rest} value={value} onChange={e => onChange(e.target.value || null)}><option value="">{empty}</option><UserOptions selected={value} /></select></span>
}

export const dateTime = (iso: string) =>
  new Date(iso).toLocaleString('ja-JP', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })

/** 開発ブランチの中では、アプリIDが「アプリID@ブランチID」になる。 */
export const isDev = (appId: string) => appId.includes('@')

export const go = (path: string) => { location.hash = '#' + path }
