import { useState } from 'react'
import { call, get, type AuthMethods, type LoginMethod } from './api'
import { LoginMethods } from './Login'
import { saveScheme, schemes, useScheme } from './theme'
import { Avatar, Form, Labeled, Modal, Pending, toast, useLoad, usePosition, useSession } from './ui'

/** 本人が自分の情報を確かめ、画面の明るさやログイン方法を変える画面。 */
export function Settings({ auth }: { auth: AuthMethods }) {
  const { me, users } = useSession()
  const position = usePosition()
  const scheme = useScheme()
  const { data: logins, error, reload } = useLoad(() => get<LoginMethod[]>('/me/logins'), [])
  const [changing, setChanging] = useState(false)
  const self = users.find(u => u.id === me.id)
  return (
    <main className="page settings">
      <h1>ユーザー設定</h1>
      <section className="panel"><h2>プロフィール</h2>
        <div className="row profile"><Avatar name={me.displayName} /><div><strong>{me.displayName}</strong><div className="muted">{me.email}</div>{self && position(self) && <div className="muted">{position(self)}</div>}</div></div>
        <small className="muted">変更が必要なときは、管理者に依頼してください。</small></section>
      <section className="panel"><h2>画面の明るさ</h2>
        <div className="checks" role="radiogroup" aria-label="画面の明るさ">{schemes.map(([value, label]) => <label key={value}><input type="radio" name="scheme" checked={scheme === value} onChange={() => saveScheme(value)} />{label}</label>)}</div>
        <small className="muted">このブラウザーだけに保存します。</small></section>
      {!logins ? <Pending error={error} /> : <>
        {logins.includes('password') && <section className="panel"><div className="row between"><h2>パスワード</h2><button onClick={() => setChanging(true)}>変更</button></div>
          <small className="muted">変更すると、ほかの端末も含めてすべてログアウトします。</small></section>}
        {(auth.oidc || auth.ad) && <LoginMethods auth={auth} logins={logins} reload={reload} />}</>}
      {changing && <PasswordModal onClose={() => setChanging(false)} />}
    </main>
  )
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
