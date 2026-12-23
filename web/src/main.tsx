import { StrictMode, useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { createRoot } from 'react-dom/client'
import { Admin } from './Admin'
import { call, can, get, setUnauthorizedHandler, type AppInfo, type AuthMethods, type Me, type Notice, type Org, type UserRef } from './api'
import { AppPage } from './AppPage'
import { Directory } from './Directory'
import { Login, LoginMethods } from './Login'
import { OrgPage } from './Org'
import { Tasks } from './Tasks'
import './styles.css'
import { dateTime, Form, go, Labeled, Modal, Pending, SessionContext, toast, toastError, Toasts, useLoad, useSession } from './ui'

function Root() {
  const [state, setState] = useState<'loading' | 'setup' | 'login' | 'ready' | 'error'>('loading')
  const [me, setMe] = useState<Me>()
  const [users, setUsers] = useState<UserRef[]>([])
  const [org, setOrg] = useState<Org>({ levels: [], departments: [] })
  const [auth, setAuth] = useState<AuthMethods>({})
  const refreshUsers = useCallback(() => { Promise.all([get<UserRef[]>('/users'), get<Org>('/org')]).then(([u, o]) => { setUsers(u); setOrg(o) }).catch(toastError) }, [])
  const start = useCallback(async () => {
    try {
      const { needsSetup, auth } = await get<{ needsSetup: boolean; auth: AuthMethods }>('/status')
      setAuth(auth)
      if (needsSetup) return setState('setup')
      const [m, u, o] = await Promise.all([get<Me>('/me'), get<UserRef[]>('/users'), get<Org>('/org')])
      setMe(m); setUsers(u); setOrg(o); setState('ready')
    } catch (e) { setState(s => (s === 'login' ? s : 'error')); if ((e as { code?: string }).code === 'unauthorized') setState('login') }
  }, [])
  useEffect(() => { setUnauthorizedHandler(() => setState('login')); void start() }, [start])
  return (
    <>
      {state === 'loading' && <Pending />}
      {state === 'error' && <div className="gate"><p>サーバーに接続できません</p><button onClick={start}>再試行</button></div>}
      {state === 'setup' && <Setup done={() => setState('login')} />}
      {state === 'login' && <Login auth={auth} done={start} />}
      {state === 'ready' && me && <SessionContext value={{ me, users, org, refreshUsers }}><Shell auth={auth} onLogout={() => setState('login')} /></SessionContext>}
      <Toasts />
    </>
  )
}

function Setup({ done }: { done: () => void }) {
  const [v, setV] = useState({ token: '', email: '', displayName: '', password: '' })
  const set = (k: keyof typeof v) => (e: { target: { value: string } }) => setV({ ...v, [k]: e.target.value })
  return (
    <div className="gate"><h1>初期設定</h1><p className="muted">最初の管理者を作成します。</p>
      <Form submit="管理者を作成" onSubmit={async () => { await call('POST', '/setup', { ...v, token: v.token.trim() }); toast('管理者を作成しました。ログインしてください'); done() }}>
        <Labeled label="セットアップトークン" hint="サーバー起動時のログに表示されています"><input required autoFocus value={v.token} onChange={set('token')} /></Labeled>
        <Labeled label="メールアドレス"><input type="email" autoComplete="username" required value={v.email} onChange={set('email')} /></Labeled>
        <Labeled label="表示名"><input required value={v.displayName} onChange={set('displayName')} /></Labeled>
        <Labeled label="パスワード" hint="10文字以上"><input type="password" autoComplete="new-password" minLength={10} required value={v.password} onChange={set('password')} /></Labeled>
      </Form>
    </div>
  )
}

const readRoute = () => location.hash.replace(/^#\/?/, '').split('/').filter(Boolean)

function Shell({ auth, onLogout }: { auth: AuthMethods; onLogout: () => void }) {
  const { me } = useSession()
  const [route, setRoute] = useState(readRoute)
  const [changing, setChanging] = useState(false)
  const [linking, setLinking] = useState(false)
  useEffect(() => {
    const on = () => setRoute(readRoute())
    addEventListener('hashchange', on)
    return () => removeEventListener('hashchange', on)
  }, [])
  const [page, a, b, c] = route
  return (
    <div className="shell">
      <header className="top">
        <a href="#/" className="brand"><img src="/icon.svg" alt="" width="20" />leaf-base</a>
        <nav><a href="#/tasks" aria-current={page === 'tasks' ? 'page' : undefined}>タスク</a>
          {can(me, 'system.admin') && <a href="#/admin" aria-current={page === 'admin' ? 'page' : undefined}>管理</a>}</nav>
        <Notifications />
        <Menu label={me.displayName}><div>
          {(auth.oidc || auth.ad) && <button onClick={() => setLinking(true)}>ログイン方法</button>}
          <button onClick={() => setChanging(true)}>パスワード変更</button>
          <button onClick={() => call('POST', '/logout').then(onLogout, toastError)}>ログアウト</button></div></Menu>
      </header>
      {page === 'apps' && a ? <AppPage key={a} appId={a} objectId={b} sub={c} /> : page === 'tasks' ? <Tasks /> : page === 'admin' ? (a === 'org' ? <OrgPage /> : a === 'directory' && auth.ad ? <Directory /> : <Admin directory={!!auth.ad} />) : <Home />}
      {changing && <PasswordModal onClose={() => setChanging(false)} />}
      {linking && <LoginMethods auth={auth} onClose={() => setLinking(false)} />}
    </div>
  )
}

function Menu({ label, children }: { label: ReactNode; children: ReactNode }) {
  const ref = useRef<HTMLDetailsElement>(null)
  useEffect(() => { // 画面の移動と、外側のクリックで閉じる
    const close = () => { if (ref.current) ref.current.open = false }
    const outside = (e: PointerEvent) => { if (!ref.current?.contains(e.target as Node)) close() }
    addEventListener('hashchange', close)
    addEventListener('pointerdown', outside)
    return () => { removeEventListener('hashchange', close); removeEventListener('pointerdown', outside) }
  }, [])
  return <details className="menu" ref={ref}><summary>{label}</summary>{children}</details>
}

function PasswordModal({ onClose }: { onClose: () => void }) {
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  return (
    <Modal title="パスワード変更" onClose={onClose}>
      <Form submit="変更" onSubmit={async () => { await call('PUT', '/me/password', { current, next }); toast('変更しました。もう一度ログインしてください'); await get('/me').catch(() => {}) }}>
        <Labeled label="現在のパスワード"><input type="password" autoComplete="current-password" required value={current} onChange={e => setCurrent(e.target.value)} /></Labeled>
        <Labeled label="新しいパスワード" hint="10文字以上"><input type="password" autoComplete="new-password" minLength={10} required value={next} onChange={e => setNext(e.target.value)} /></Labeled>
      </Form>
    </Modal>
  )
}

function Notifications() {
  const { data, reload } = useLoad(() => get<{ items: Notice[]; unread: number }>('/notifications'), [])
  useEffect(() => { const t = setInterval(() => { if (!document.hidden) void reload() }, 30000); return () => clearInterval(t) }, [reload])
  const read = (id: string) => call('POST', '/notifications/read', { id }).then(reload, toastError)
  return (
    <Menu label={<>通知{!!data?.unread && <b className="badge">{data.unread}</b>}</>}>
      <div className="notices">
        {!!data?.unread && <button onClick={() => read('')}>すべて既読にする</button>}
        {data?.items.length === 0 && <p className="muted pad">通知はありません</p>}
        {data?.items.map(n => <a key={n.id} href={n.linkUrl || '#/'} className={n.isRead ? '' : 'unread'} onClick={() => { if (!n.isRead) void read(n.id) }}>
          <strong>{n.title}</strong><span>{n.body}</span><small className="muted">{dateTime(n.createdAt)}</small></a>)}
      </div></Menu>
  )
}

function Home() {
  const { me } = useSession()
  const { data: apps, error } = useLoad(() => get<AppInfo[]>('/apps'), [])
  const [creating, setCreating] = useState(false)
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  if (!apps) return <Pending error={error} />
  const manage = me.permissions.some(p => p.action === 'system.admin' || (p.action === 'app.manage' && p.appId === '*'))
  return (
    <main className="page">
      <div className="row between"><h1>アプリ</h1>{manage && <button className="primary" onClick={() => setCreating(true)}>アプリを作成</button>}</div>
      {apps.length === 0 && <p className="muted">{manage ? 'アプリはまだありません。最初のアプリを作成してください。' : '利用できるアプリがありません。管理者に問い合わせてください。'}</p>}
      <div className="cards">{apps.map(a => <a key={a.id} className="card" href={`#/apps/${a.id}`}><strong>{a.name}</strong><span className="muted">{a.description}</span></a>)}</div>
      {creating && <Modal title="アプリを作成" onClose={() => setCreating(false)}>
        <Form submit="作成" onSubmit={async () => go('/apps/' + (await call<{ id: string }>('POST', '/apps', { name, description })).id)}>
          <Labeled label="アプリ名" required><input required autoFocus value={name} onChange={e => setName(e.target.value)} /></Labeled>
          <Labeled label="説明"><input value={description} onChange={e => setDescription(e.target.value)} /></Labeled>
        </Form></Modal>}
    </main>
  )
}

createRoot(document.getElementById('root')!).render(<StrictMode><Root /></StrictMode>)
