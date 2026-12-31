import { StrictMode, useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { createRoot } from 'react-dom/client'
import { Admin } from './Admin'
import { call, can, get, setUnauthorizedHandler, type AppInfo, type AuthMethods, type Me, type Notice, type Org, type UserRef } from './api'
import { AppPage } from './AppPage'
import { AppSearch } from './AppSearch'
import { Directory } from './Directory'
import { Login } from './Login'
import { OrgPage } from './Org'
import { Settings } from './Settings'
import { Setup, setupDone } from './Setup'
import { Tasks } from './Tasks'
import { Icon } from './icons'
import './styles.css'
import { ColorPicker, standard } from './theme'
import { Avatar, dateTime, Form, go, Labeled, Modal, Pending, SessionContext, toastError, Toasts, useLoad, useSession } from './ui'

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
      if (needsSetup || location.hash === setupDone) return setState('setup')
      const [m, u, o] = await Promise.all([get<Me>('/me'), get<UserRef[]>('/users'), get<Org>('/org')])
      setMe(m); setUsers(u); setOrg(o); setState('ready')
    } catch (e) { setState(s => (s === 'login' ? s : 'error')); if ((e as { code?: string }).code === 'unauthorized') setState('login') }
  }, [])
  useEffect(() => { setUnauthorizedHandler(() => setState('login')); void start() }, [start])
  return (
    <>
      {state === 'loading' && <Pending />}
      {state === 'error' && <div className="gate"><p>サーバーに接続できません</p><button onClick={start}>再試行</button></div>}
      {state === 'setup' && <Setup done={start} />}
      {state === 'login' && <Login auth={auth} done={start} />}
      {state === 'ready' && me && <SessionContext value={{ me, users, org, refreshUsers }}><Shell auth={auth} onLogout={() => setState('login')} /></SessionContext>}
      <Toasts />
    </>
  )
}

const readRoute = () => location.hash.replace(/^#\/?/, '').split('/').filter(Boolean)

function Shell({ auth, onLogout }: { auth: AuthMethods; onLogout: () => void }) {
  const { me, users } = useSession()
  const [route, setRoute] = useState(readRoute)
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
        {page === 'apps' && a && <AppSearch key={a} appId={a} />}
        <Notifications />
        <Menu name={me.displayName} label={<Avatar user={users.find(u => u.id === me.id) ?? me} />}><div>
          <strong className="who">{me.displayName}</strong>
          <button onClick={e => { e.currentTarget.closest('details')!.open = false; go('/settings') }}>ユーザー設定</button>
          <button onClick={() => call('POST', '/logout').then(onLogout, toastError)}>ログアウト</button></div></Menu>
      </header>
      {page === 'apps' && a ? <AppPage key={a} appId={a} objectId={b} sub={c} /> : page === 'tasks' ? <Tasks /> : page === 'settings' ? <Settings auth={auth} /> : page === 'admin' ? (a === 'org' ? <OrgPage /> : a === 'directory' && auth.ad ? <Directory /> : <Admin directory={!!auth.ad} />) : <Home />}
    </div>
  )
}

// 見出しはアイコンだけなので、何のメニューかを name で伝える
function Menu({ name, label, children }: { name: string; label: ReactNode; children: ReactNode }) {
  const ref = useRef<HTMLDetailsElement>(null)
  useEffect(() => { // 画面の移動と、外側のクリックで閉じる
    const close = () => { if (ref.current) ref.current.open = false }
    const outside = (e: PointerEvent) => { if (!ref.current?.contains(e.target as Node)) close() }
    addEventListener('hashchange', close)
    addEventListener('pointerdown', outside)
    return () => { removeEventListener('hashchange', close); removeEventListener('pointerdown', outside) }
  }, [])
  return <details className="menu" ref={ref}><summary aria-label={name} title={name}>{label}</summary>{children}</details>
}

function Notifications() {
  const { data, reload } = useLoad(() => get<{ items: Notice[]; unread: number }>('/notifications'), [])
  useEffect(() => { const t = setInterval(() => { if (!document.hidden) void reload() }, 30000); return () => clearInterval(t) }, [reload])
  const read = (id: string) => call('POST', '/notifications/read', { id }).then(reload, toastError)
  return (
    <Menu name={data?.unread ? `通知（未読${data.unread}件）` : '通知'} label={<><Icon name="bell" />{!!data?.unread && <b className="badge">{data.unread > 99 ? '99+' : data.unread}</b>}</>}>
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
  const [color, setColor] = useState('')
  if (!apps) return <Pending error={error} />
  const manage = me.permissions.some(p => p.action === 'system.admin' || (p.action === 'app.manage' && p.appId === '*'))
  return (
    <main className="page">
      <div className="row between"><h1>アプリ</h1>{manage && <button className="primary" onClick={() => setCreating(true)}>アプリを作成</button>}</div>
      {apps.length === 0 && <p className="muted">{manage ? 'アプリはまだありません。最初のアプリを作成してください。' : '利用できるアプリがありません。管理者に問い合わせてください。'}</p>}
      <div className="cards">{apps.map(a => <a key={a.id} className="card" style={{ borderLeftColor: a.color || standard }} href={`#/apps/${a.id}`}><strong>{a.name}</strong><span className="muted">{a.description}</span></a>)}</div>
      {creating && <Modal title="アプリを作成" onClose={() => setCreating(false)}>
        <Form submit="作成" onSubmit={async () => go('/apps/' + (await call<{ id: string }>('POST', '/apps', { name, description, color })).id)}>
          <Labeled label="アプリ名" required><input required autoFocus value={name} onChange={e => setName(e.target.value)} /></Labeled>
          <Labeled label="説明"><input value={description} onChange={e => setDescription(e.target.value)} /></Labeled>
          <ColorPicker value={color} onChange={setColor} />
        </Form></Modal>}
    </main>
  )
}

createRoot(document.getElementById('root')!).render(<StrictMode><Root /></StrictMode>)
