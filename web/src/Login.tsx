import { useState } from 'react'
import { call, can, get, type AuthMethods, type LoginMethod } from './api'
import { Form, Labeled, Modal, Pending, toast, useLoad, useSession } from './ui'

/** 認証サーバーへ移動する。戻り先と違うアドレスで開いているときは、先にそのアドレスで開き直す。 */
async function startOIDC(oidc: NonNullable<AuthMethods['oidc']>, link: boolean) {
  if (oidc.url !== location.origin) { location.href = oidc.url; return }
  location.href = (await call<{ url: string }>('POST', '/auth/oidc', { link })).url
}

function ADFields({ v, set }: { v: { username: string; password: string }; set: (v: { username: string; password: string }) => void }) {
  return <>
    <Labeled label="ユーザー名" hint="Windowsにログオンするときの名前"><input autoComplete="username" autoCapitalize="none" spellCheck={false} required autoFocus value={v.username} onChange={e => set({ ...v, username: e.target.value })} /></Labeled>
    <Labeled label="Windowsのパスワード"><input type="password" autoComplete="current-password" required value={v.password} onChange={e => set({ ...v, password: e.target.value })} /></Labeled>
  </>
}

export function Login({ auth, done }: { auth: AuthMethods; done: () => Promise<void> }) {
  const { oidc, ad } = auth
  const [local, setLocal] = useState(!oidc && !ad)
  const [v, setV] = useState({ username: '', password: '' })
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  return (
    <div className="gate"><h1>leaf-base</h1>
      {!local && oidc && <Form submit={oidc.label} onSubmit={() => startOIDC(oidc, false)}>{null}</Form>}
      {!local && ad && <>{oidc && <p className="or muted">または</p>}
        <Form submit={ad.label + 'でログイン'} onSubmit={async () => { await call('POST', '/auth/ad', v); await done() }}><ADFields v={v} set={setV} /></Form></>}
      {local && <Form submit="ログイン" onSubmit={async () => { await call('POST', '/login', { email, password }); await done() }}>
        <Labeled label="メールアドレス"><input type="email" autoComplete="username" required autoFocus value={email} onChange={e => setEmail(e.target.value)} /></Labeled>
        <Labeled label="パスワード"><input type="password" autoComplete="current-password" required value={password} onChange={e => setPassword(e.target.value)} /></Labeled>
      </Form>}
      {(oidc || ad) && <button className="link" onClick={() => setLocal(!local)}>{local ? '社内アカウントでログイン' : 'leaf-baseのパスワードでログイン'}</button>}
    </div>
  )
}

/** ログイン中の本人が、社内アカウントを自分に連携する。 */
export function LoginMethods({ auth, onClose }: { auth: AuthMethods; onClose: () => void }) {
  const { me } = useSession()
  const { data: logins, error, reload } = useLoad(() => get<LoginMethod[]>('/me/logins'), [])
  const [v, setV] = useState({ username: '', password: '' })
  const { oidc, ad } = auth
  if (!logins) return <Modal title="ログイン方法" onClose={onClose}><Pending error={error} /></Modal>
  return (
    <Modal title="ログイン方法" onClose={onClose}>
      <p>{logins.includes('password') ? 'leaf-baseのパスワードでログインできます。' : 'leaf-baseのパスワードは使っていません。'}</p>
      {logins.includes('password') && <p className="muted">{can(me, 'system.admin')
        ? '管理者は、認証サーバーが止まったときのために、連携したあともパスワードでログインできます。'
        : '社内アカウントと連携すると、次からはそのアカウントでログインします。leaf-baseのパスワードは使えなくなります。'}</p>}
      {oidc && <section><h2>{oidc.label}</h2>{logins.includes('oidc') ? <p>連携済みです。</p>
        : <Form submit="連携する" onSubmit={() => startOIDC(oidc, true)}>{null}</Form>}</section>}
      {ad && <section><h2>{ad.label}</h2>{logins.includes('ad') ? <p>連携済みです。</p>
        : <Form submit="連携する" onSubmit={async () => { await call('POST', '/auth/ad/link', v); setV({ username: '', password: '' }); toast('連携しました'); await reload() }}><ADFields v={v} set={setV} /></Form>}</section>}
    </Modal>
  )
}
