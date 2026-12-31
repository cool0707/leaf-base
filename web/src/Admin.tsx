import { useState } from 'react'
import { call, get, type AppInfo, type LoginMethod, type Permission, type Role, type ServerInfo, type User } from './api'
import { ServerForm, ServerURLs } from './Setup'
import { Avatar, Form, go, Labeled, Modal, orgTree, Pending, toast, toastError, useLoad, usePosition, useSession } from './ui'

const actionLabels: Record<string, string> = { 'record.read': '閲覧', 'branch.write': '閲覧・ブランチで編集', 'record.write': '閲覧・編集', 'branch.merge': '閲覧・ブランチの承認', 'app.manage': 'アプリの管理', 'system.admin': 'システム管理' }

const loginLabels: Record<LoginMethod, string> = { password: 'パスワード', oidc: '会社アカウント(OIDC)', ad: 'Active Directory' }

export function Admin({ directory }: { directory: boolean }) {
  const { refreshUsers } = useSession()
  const position = usePosition()
  const { data, error, reload } = useLoad(async () => {
    const [users, roles, apps, backups] = await Promise.all([get<User[]>('/admin/users'), get<Role[]>('/admin/roles'), get<AppInfo[]>('/apps'), get<{ name: string; bytes: number }[]>('/admin/backups')])
    return { users, roles, apps, backups }
  }, [])
  const [user, setUser] = useState<User | 'new'>()
  const [role, setRole] = useState<Role>()
  const [busy, setBusy] = useState(false)
  if (!data) return <Pending error={error} />
  const { users, roles, apps, backups } = data
  const roleName = (id: string) => roles.find(r => r.id === id)?.name
  const appName = (id: string) => (id === '*' ? '全アプリ' : apps.find(a => a.id === id)?.name ?? '不明なアプリ')
  return (
    <main className="page">
      <div className="row between"><h1>ユーザー</h1><button className="primary" onClick={() => setUser('new')}>ユーザーを追加</button></div>
      <table className="plain users"><thead><tr><th>表示名</th><th>メールアドレス</th><th>ロール</th><th>ログイン方法</th><th>状態</th><th /></tr></thead><tbody>
        {users.map(u => <tr key={u.id}><td><div className="row"><Avatar user={u} /><div>{u.displayName}{position(u) && <div className="muted">{position(u)}</div>}</div></div></td><td>{u.email}</td><td>{[...u.roleIds.map(id => roleName(id)), ...u.autoRoleIds.map(id => roleName(id) + '(自動)')].join('、')}</td>
          <td>{u.logins.map(l => loginLabels[l]).join('、') || 'なし'}</td><td>{u.active ? '有効' : '無効'}</td><td className="row end"><button onClick={() => setUser(u)}>編集</button></td></tr>)}</tbody></table>
      <div className="row between"><h1>ロール</h1><button onClick={() => setRole({ id: '', name: '', permissions: [] })}>ロールを追加</button></div>
      <table className="plain"><tbody>{roles.map(r => <tr key={r.id}><td>{r.name}</td><td>{r.permissions.map(p => <span className="chip" key={p.appId + p.action}>{p.action === 'system.admin' ? '' : appName(p.appId) + ': '}{actionLabels[p.action]}</span>)}</td>
        <td className="row end"><button onClick={() => setRole(r)}>編集</button></td></tr>)}</tbody></table>
      <ServerSection />
      <div className="row between"><h1>部署</h1><button onClick={() => go('/admin/org')}>設定</button></div>
      {directory && <><div className="row between"><h1>Active Directoryとの対応</h1><button onClick={() => go('/admin/directory')}>設定</button></div>
        <p className="muted">ADのグループや属性に応じて、ロール・部署・役職を自動で付けます。</p></>}
      <div className="row between"><h1>バックアップ</h1><button disabled={busy} onClick={() => {
        setBusy(true); call('POST', '/admin/backups').then(() => { toast('バックアップを作成しました'); return reload() }).catch(toastError).finally(() => setBusy(false))
      }}>{busy ? '作成中…' : '今すぐ作成'}</button></div>
      {backups.length === 0 ? <p className="muted">バックアップはまだありません</p> : <table className="plain"><tbody>{backups.map(b => <tr key={b.name}><td>{b.name}</td><td className="num">{(b.bytes / 1024 / 1024).toFixed(1)} MB</td></tr>)}</tbody></table>}
      {user && <UserForm user={user === 'new' ? undefined : user} roles={roles} onClose={() => setUser(undefined)} saved={async () => { await reload(); refreshUsers() }} />}
      {role && <RoleForm role={role} apps={apps} onClose={() => setRole(undefined)} saved={reload} />}
    </main>
  )
}

function ServerSection() {
  const { data, error, reload } = useLoad(() => get<ServerInfo>('/admin/server'), [])
  const [editing, setEditing] = useState(false)
  return <>
    <div className="row between"><h1>接続</h1>{data && !data.fixed && <button onClick={() => setEditing(true)}>変更</button>}</div>
    {!data ? <Pending error={error} /> : data.fixed ? <p className="muted">サーバーの起動時の引数で決められています。</p>
      : data.lan ? <ServerURLs info={data} /> : <p>サーバーのパソコンからだけ開けます(ポート{data.port})。</p>}
    {editing && data && <Modal title="接続" onClose={() => setEditing(false)}><ServerForm initial={data} submit="保存" done={() => { setEditing(false); toast('保存しました'); void reload() }} /></Modal>}
  </>
}

function UserForm({ user, roles, onClose, saved }: { user?: User; roles: Role[]; onClose: () => void; saved: () => Promise<void> }) {
  const [v, setV] = useState({ email: user?.email ?? '', displayName: user?.displayName ?? '', password: '', active: user?.active ?? true, departmentId: user?.departmentId ?? '', title: user?.title ?? '', roleIds: user?.roleIds ?? ['member'] })
  const { org, users } = useSession()
  const titles = [...new Set(users.map(u => u.title).filter(Boolean))].sort()
  const linked = user?.logins.filter(l => l !== 'password') ?? []
  const unlink = async (l: LoginMethod) => {
    if (!confirm(`${user!.displayName} さんの「${loginLabels[l]}」との連携を解除しますか? ログイン中の画面もすべてログアウトします。`)) return
    try { await call('DELETE', `/admin/users/${user!.id}/logins/${l}`); toast('連携を解除しました'); await saved(); onClose() } catch (e) { toastError(e) }
  }
  return (
    <Modal title={user ? 'ユーザーを編集' : 'ユーザーを追加'} onClose={onClose}>
      <Form submit="保存" onSubmit={async () => { await call(user ? 'PUT' : 'POST', '/admin/users' + (user ? '/' + user.id : ''), v); await saved(); onClose() }}>
        <Labeled label="表示名" required><input required autoFocus value={v.displayName} onChange={e => setV({ ...v, displayName: e.target.value })} /></Labeled>
        <Labeled label="メールアドレス" required><input type="email" required value={v.email} onChange={e => setV({ ...v, email: e.target.value })} /></Labeled>
        <Labeled label="部署"><select value={v.departmentId} onChange={e => setV({ ...v, departmentId: e.target.value })}><option value="">なし</option>{orgTree(org).map(({ d, path }) => <option key={d.id} value={d.id}>{path}</option>)}</select></Labeled>
        <Labeled label="役職" hint={user?.logins.includes('ad') ? '「Active Directoryとの対応」で更新する設定にしていると、部署と役職は次のログインでADの値に戻ります' : undefined}><input list="titles" maxLength={100} value={v.title} onChange={e => setV({ ...v, title: e.target.value })} /></Labeled><datalist id="titles">{titles.map(t => <option key={t} value={t} />)}</datalist>
        <Labeled label={user ? 'パスワードの再設定' : '初期パスワード'} hint={!user ? '10文字以上' : user.logins.includes('password') ? '変更しない場合は空のままにします' : '社内アカウントだけでログインしています。設定すると、パスワードでもログインできるようになります'}><input type="password" autoComplete="new-password" minLength={10} required={!user} value={v.password} onChange={e => setV({ ...v, password: e.target.value })} /></Labeled>
        <fieldset><legend>ロール</legend>{roles.map(r => <label className="check" key={r.id}><input type="checkbox" checked={v.roleIds.includes(r.id)}
          onChange={e => setV({ ...v, roleIds: e.target.checked ? [...v.roleIds, r.id] : v.roleIds.filter(x => x !== r.id) })} />{r.name}</label>)}
          {!!user?.autoRoleIds.length && <p className="muted">このほかに、ADに基づいて自動で付いています: {user.autoRoleIds.map(id => roles.find(r => r.id === id)?.name).join('、')}</p>}</fieldset>
        {linked.length > 0 && <fieldset><legend>社内アカウントとの連携</legend>{linked.map(l => <div className="row between" key={l}>{loginLabels[l]}<button type="button" onClick={() => unlink(l)}>解除</button></div>)}</fieldset>}
        {user && <label className="check"><input type="checkbox" checked={v.active} onChange={e => setV({ ...v, active: e.target.checked })} />有効(外すとログインできなくなります)</label>}
      </Form>
    </Modal>
  )
}

function RoleForm({ role, apps, onClose, saved }: { role: Role; apps: AppInfo[]; onClose: () => void; saved: () => Promise<void> }) {
  const [name, setName] = useState(role.name)
  const [perms, setPerms] = useState<Permission[]>(role.permissions)
  const set = (i: number, p: Partial<Permission>) => setPerms(perms.map((x, j) => {
    if (j !== i) return x
    const n = { ...x, ...p }
    return n.action === 'system.admin' ? { ...n, appId: '*' } : n
  }))
  return (
    <Modal title={role.id ? 'ロールを編集' : 'ロールを追加'} onClose={onClose}>
      <Form submit="保存" onSubmit={async () => { await call(role.id ? 'PUT' : 'POST', '/admin/roles' + (role.id ? '/' + role.id : ''), { name, permissions: perms }); await saved(); onClose() }}>
        <Labeled label="ロール名" required><input required autoFocus value={name} onChange={e => setName(e.target.value)} /></Labeled>
        <fieldset><legend>権限</legend>{perms.map((p, i) => <div className="row" key={i}>
          <select aria-label="対象アプリ" disabled={p.action === 'system.admin'} value={p.appId} onChange={e => set(i, { appId: e.target.value })}><option value="*">全アプリ</option>{apps.map(a => <option key={a.id} value={a.id}>{a.name}</option>)}</select>
          <select aria-label="操作" value={p.action} onChange={e => set(i, { action: e.target.value })}>{Object.entries(actionLabels).map(([k, l]) => <option key={k} value={k}>{l}</option>)}</select>
          <button type="button" className="icon" aria-label="権限を削除" onClick={() => setPerms(perms.filter((_, j) => j !== i))}>✕</button></div>)}
          <button type="button" onClick={() => setPerms([...perms, { appId: '*', action: 'record.read' }])}>+ 権限を追加</button>
          <p className="muted">テーブルや項目ごとの制限は、アプリの「項目の設定」→「権限を設定」で行います。</p></fieldset>
      </Form>
    </Modal>
  )
}
