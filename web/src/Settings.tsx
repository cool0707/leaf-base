import { useRef, useState, type ChangeEvent } from 'react'
import { call, get, type AuthMethods, type LoginMethod, type UserRef } from './api'
import { LoginMethods } from './Login'
import { avatarPresets, ColorPicker, saveScheme, schemes, useScheme } from './theme'
import { Avatar, Form, Labeled, Modal, Pending, toast, toastError, useLoad, usePosition, useSession } from './ui'

/** 本人が自分の情報を確かめ、画面の明るさやログイン方法を変える画面。 */
export function Settings({ auth }: { auth: AuthMethods }) {
  const scheme = useScheme()
  const { data: logins, error, reload } = useLoad(() => get<LoginMethod[]>('/me/logins'), [])
  const [changing, setChanging] = useState(false)
  return (
    <main className="page settings">
      <h1>ユーザー設定</h1>
      <Profile />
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

function Profile() {
  const { me, users, refreshUsers } = useSession()
  const position = usePosition()
  const user: UserRef = users.find(u => u.id === me.id) ?? { ...me, active: true, departmentId: '', title: '', avatarColor: '', avatarFile: '' }
  const [draft, setDraft] = useState<string>()
  const [busy, setBusy] = useState(false)
  const picker = useRef<HTMLInputElement>(null)
  const color = draft ?? user.avatarColor
  const run = async (fn: () => Promise<void>, done: string) => {
    setBusy(true)
    try { await fn(); refreshUsers(); toast(done) } catch (e) { toastError(e) } finally { setBusy(false) }
  }
  const upload = (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    e.target.value = '' // 同じファイルを選び直せるようにする
    if (file) void run(async () => call('PUT', '/me/avatar', await square(file)), '画像を変更しました')
  }
  return (
    <section className="panel"><h2>プロフィール</h2>
      <div className="row profile"><Avatar user={user} color={color} /><div><strong>{me.displayName}</strong><div className="muted">{me.email}</div>{position(user) && <div className="muted">{position(user)}</div>}</div></div>
      <small className="muted">名前や部署などの変更は、管理者に依頼してください。</small>
      <div className="row"><input ref={picker} type="file" accept="image/*" hidden onChange={upload} />
        <button disabled={busy} onClick={() => picker.current?.click()}>{user.avatarFile ? '画像を変更' : '画像をアップロード'}</button>
        {user.avatarFile && <button className="danger" disabled={busy} onClick={() => run(() => call('DELETE', '/me/avatar'), '画像を削除しました')}>画像を削除</button>}</div>
      {!user.avatarFile && <><ColorPicker legend="アイコンの背景色" presets={avatarPresets} base="#ffffff" value={color} onChange={setDraft} />
        {color !== user.avatarColor && <div className="row end"><button disabled={busy} onClick={() => setDraft(undefined)}>取り消す</button><button className="primary" disabled={busy} onClick={() => run(() => call('PUT', '/me/avatar-color', { color }), '背景色を変更しました')}>背景色を保存</button></div>}</>}
    </section>
  )
}

/** 画像の中央を正方形に切り抜いて縮める。大きな写真もそのまま選べ、撮影場所などの情報も送らずに済む。 */
async function square(file: File): Promise<Blob> {
  const size = 256
  const image = await createImageBitmap(file).catch(() => { throw new Error('この画像は読み込めません。JPEGやPNGの画像を選んでください') })
  const side = Math.min(image.width, image.height)
  const canvas = document.createElement('canvas')
  canvas.width = canvas.height = size
  const g = canvas.getContext('2d')!
  g.fillStyle = '#fff' // 透明な部分は白にする
  g.fillRect(0, 0, size, size)
  g.imageSmoothingQuality = 'high'
  g.drawImage(image, (image.width - side) / 2, (image.height - side) / 2, side, side, 0, 0, size, size)
  image.close()
  return new Promise((ok, fail) => canvas.toBlob(b => (b ? ok(b) : fail(new Error('画像を変換できませんでした'))), 'image/jpeg', 0.9))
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
