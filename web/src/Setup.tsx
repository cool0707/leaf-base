import { useEffect, useState } from 'react'
import { ApiError, call, get, type ServerInfo } from './api'
import { Form, go, Labeled, toastError } from './ui'

/** ポートを変えたあと、新しいアドレスで続きを開くための目印。 */
export const setupDone = '#/setup/done'
const steps = ['管理者', '使う範囲', '完了']

/** 最初の起動で開く画面。管理者を作り、だれが使うかを決める。 */
export function Setup({ done }: { done: () => Promise<void> }) {
  // ダブルクリックで起動すると、トークンの付いたアドレスが開く
  const [token] = useState(() => /^#\/setup\/(\w+)$/.exec(location.hash)?.[1] ?? '')
  const [asking, setAsking] = useState(!token)
  const [v, setV] = useState({ token, displayName: '', email: '', password: '', again: '' })
  const [server, setServer] = useState<ServerInfo>()
  const [resumed] = useState(location.hash === setupDone)
  const [step, setStep] = useState(resumed ? 2 : 0)
  useEffect(() => { if (resumed) get<ServerInfo>('/admin/server').then(setServer).catch(toastError) }, [resumed])
  const set = (k: keyof typeof v) => (e: { target: { value: string } }) => setV({ ...v, [k]: e.target.value })
  const create = async () => {
    if (v.password !== v.again) throw new Error('2つのパスワードが違います。もう一度入力してください')
    const { again: _, ...input } = v
    try { await call('POST', '/setup', { ...input, token: v.token.trim() }) } catch (e) {
      if (e instanceof ApiError && e.code === 'forbidden') setAsking(true)
      throw e
    }
    go('/') // 使い終わったトークンをアドレス欄から消す
    await call('POST', '/login', { email: v.email, password: v.password })
    const info = await get<ServerInfo>('/admin/server')
    setServer(info)
    setStep(info.fixed ? 2 : 1)
  }
  return (
    <div className="gate wide"><h1>leaf-baseの初期設定</h1>
      <ol className="steps">{steps.map((s, i) => (i !== 1 || !server?.fixed) && <li key={s} aria-current={i === step ? 'step' : undefined} className={i < step ? 'past' : ''}>{s}</li>)}</ol>
      {step === 0 && <><p>最初の管理者を作ります。ほかの人は、あとから管理者が追加します。</p>
        <Form submit="管理者を作成" onSubmit={create}>
          {asking && <Labeled label="セットアップトークン" hint="サーバーを起動したときの画面かログに表示されています"><input required autoFocus value={v.token} onChange={set('token')} /></Labeled>}
          <Labeled label="表示名" hint="例: 佐藤 花子"><input autoComplete="name" required autoFocus={!asking} value={v.displayName} onChange={set('displayName')} /></Labeled>
          <Labeled label="メールアドレス" hint="ログインに使います。メールは送りません"><input type="email" autoComplete="username" required value={v.email} onChange={set('email')} /></Labeled>
          <Labeled label="パスワード" hint="10文字以上"><input type="password" autoComplete="new-password" minLength={10} required value={v.password} onChange={set('password')} /></Labeled>
          <Labeled label="パスワード(確認)"><input type="password" autoComplete="new-password" required value={v.again} onChange={set('again')} /></Labeled>
        </Form></>}
      {step === 1 && server && <><p>だれが使うかを選びます。あとから「管理」画面で変更できます。</p>
        <ServerForm initial={server} submit="次へ" next={setupDone} done={s => { setServer(s); setStep(2) }} /></>}
      {step === 2 && server && <>
        <p>準備ができました。</p>
        {server.lan && !server.fixed && <ServerURLs info={server} />}
        {server.console && <p className="muted">黒い画面(コンソール)を閉じると leaf-base が止まります。次に使うときは、もう一度 leaf-base を起動してください。</p>}
        <Form submit="使い始める" onSubmit={() => { go('/'); return done() }}>{null}</Form></>}
    </div>
  )
}

/** ほかの人に伝えるアドレス。 */
export function ServerURLs({ info }: { info: ServerInfo }) {
  return <div className="sheet"><p>ほかのパソコンからは、次のいずれかのアドレスで開きます。</p>
    <ul>{info.urls.map(u => <li key={u}><code>{u}</code></li>)}</ul>
    <p className="muted">開けないときは、サーバーのパソコンのファイアウォールで、ポート{info.port}の受信を許可してください。</p></div>
}

export function ServerForm({ initial, submit, next, done }: { initial: ServerInfo; submit: string; next?: string; done: (s: ServerInfo) => void }) {
  const [lan, setLan] = useState(initial.lan)
  const [port, setPort] = useState(String(initial.port))
  return (
    <Form submit={submit} onSubmit={async () => {
      const s = await call<ServerInfo>('PUT', '/admin/server', { lan, port: Number(port) })
      if (s.port !== initial.port && location.port === String(initial.port)) { // 今のアドレスは使えなくなった
        location.href = `${location.protocol}//${location.hostname}:${s.port}/${next ?? location.hash}`
        return
      }
      done(s)
    }}>
      <fieldset className="choices"><legend>使う範囲</legend>
        <label className="check"><input type="radio" name="lan" checked={!lan} onChange={() => setLan(false)} /><span>このパソコンだけ<small className="muted">試しに使うときや、1人で使うとき</small></span></label>
        <label className="check"><input type="radio" name="lan" checked={lan} onChange={() => setLan(true)} /><span>社内のほかのパソコンからも使う<small className="muted">Windowsから通信の許可を求められたら、「許可」を選んでください</small></span></label>
      </fieldset>
      <Labeled label="ポート番号" hint="ふつうは変えなくて構いません"><input type="number" min={1} max={65535} required value={port} onChange={e => setPort(e.target.value)} /></Labeled>
    </Form>
  )
}
