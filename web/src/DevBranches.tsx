import { useState } from 'react'
import { call, get, type DevBranch, type RestorePoint, type SchemaChange, type SchemaDiff } from './api'
import { BackLink, dateTime, Form, go, Labeled, Modal, Pending, toast, toastError, useLoad, UserName } from './ui'

const statuses = { open: '作業中', merged: '反映済み', discarded: '破棄' }
const actions = { CREATE: '追加', UPDATE: '変更', DELETE: '削除' }
const kinds = { object: 'テーブル', field: '項目', view: 'ビュー' }
type Takes = Record<string, 'main' | 'branch'>

export function DevList({ appId, restored }: { appId: string; restored: () => Promise<void> }) {
  const base = `/apps/${appId}/dev-branches`
  const { data, error } = useLoad(() => get<DevBranch[]>(base), [base])
  const [creating, setCreating] = useState(false)
  const [shown, setShown] = useState<DevBranch>()
  const [name, setName] = useState('')
  const [withData, setWithData] = useState(false)
  if (!data) return <Pending error={error} />
  return (
    <div className="page">
      <div className="row between"><h1>開発ブランチ</h1><button className="primary" onClick={() => setCreating(true)}>+ 開発ブランチを作成</button></div>
      <p className="muted">テーブルや項目、ビューの変更を、本番とは別の環境で試してから反映できます。項目の型の変更もここで行います。</p>
      {data.length > 0 && <table className="plain"><thead><tr><th>名前</th><th>状態</th><th>データ</th><th>作成</th><th>完了</th></tr></thead><tbody>
        {data.map(b => <tr key={b.id}>
          <td>{b.status !== 'open' ? b.status === 'merged' ? <button className="link" onClick={() => setShown(b)}>{b.name}</button> : b.name
            : b.broken ? <>{b.name} <small className="err">ファイルを開けません</small> <button className="danger" onClick={() => { if (confirm(`開発ブランチ「${b.name}」を破棄しますか？`)) call('DELETE', `${base}/${b.id}`).then(() => location.reload(), toastError) }}>破棄</button></>
              : <a href={`#/apps/${appId}@${b.id}`}>{b.name}</a>}</td>
          <td><span className="chip">{statuses[b.status]}</span></td><td>{b.withData ? 'データ込み' : '構造のみ'}</td>
          <td><UserName id={b.createdBy} /> <small className="muted">{dateTime(b.createdAt)}</small></td>
          <td>{b.closedAt && <><UserName id={b.closedBy} /> <small className="muted">{dateTime(b.closedAt)}</small></>}</td></tr>)}</tbody></table>}
      <RestorePoints appId={appId} restored={restored} />
      {shown && <Modal title={`反映した変更: ${shown.name}`} wide onClose={() => setShown(undefined)}><div className="stack">{shown.summary.map(c => <ChangeCard key={c.key} change={c} />)}</div></Modal>}
      {creating && <Modal title="開発ブランチを作成" onClose={() => setCreating(false)}>
        <Form submit="作成" onSubmit={async () => go(`/apps/${appId}@${(await call<{ id: string }>('POST', base, { name, withData })).id}`)}>
          <Labeled label="ブランチ名" required hint="例: 見積テーブルの追加"><input required autoFocus value={name} onChange={e => setName(e.target.value)} /></Labeled>
          <fieldset><legend>レコード</legend>
            <label className="check"><input type="radio" name="data" checked={!withData} onChange={() => setWithData(false)} />複製しない(構造のみ)</label>
            <label className="check"><input type="radio" name="data" checked={withData} onChange={() => setWithData(true)} />本番のレコードを複製する</label>
            {withData && <small className="muted">個人情報などもそのまま複製されます。開発ブランチで変更したレコードは、本番には反映されません。</small>}</fieldset>
        </Form></Modal>}
    </div>
  )
}

function RestorePoints({ appId, restored }: { appId: string; restored: () => Promise<void> }) {
  const { data, error, reload } = useLoad(() => get<RestorePoint[]>(`/apps/${appId}/restore-points`), [appId])
  const [busy, setBusy] = useState(false)
  if (!data) return error ? <Pending error={error} /> : null
  if (data.length === 0) return null
  const restore = async (p: RestorePoint) => {
    if (!confirm(`アプリ全体を ${dateTime(p.createdAt)} の時点に戻しますか？\n\nそれより後に入力・変更したレコードと構造は、すべて失われます。\n(今の状態も復元ポイントとして残します)`)) return
    setBusy(true)
    try { await call('POST', `/apps/${appId}/restore`, { name: p.name }); toast('復元しました'); await Promise.all([restored(), reload()]) } catch (e) { toastError(e) } finally { setBusy(false) }
  }
  return <>
    <h2>復元ポイント</h2>
    <p className="muted">構造を反映する直前の状態です。問題があったときに、このアプリだけを戻せます。</p>
    <table className="plain"><thead><tr><th>日時</th><th>内容</th><th className="num">サイズ</th><th /></tr></thead><tbody>
      {data.map(p => <tr key={p.name}><td>{dateTime(p.createdAt)}</td><td>{p.kind === 'merge' ? `「${p.branch}」の反映前` : '復元を行う前'}</td>
        <td className="num">{(p.bytes / 1048576).toFixed(1)} MB</td><td className="row end"><button disabled={busy} onClick={() => restore(p)}>この時点に戻す</button></td></tr>)}</tbody></table>
  </>
}

export function DevBar({ appId, review }: { appId: string; review: boolean }) {
  const [main, id] = appId.split('@')
  const { data } = useLoad(() => get<DevBranch[]>(`/apps/${main}/dev-branches`), [main])
  const b = data?.find(x => x.id === id)
  return (
    <div className="branchbar dev">
      <BackLink to={`/apps/${main}`} label="本番に戻る" />
      <strong>開発ブランチ: {b?.name}</strong><span className="chip">{b?.withData ? 'データ込み' : '構造のみ'}</span><span className="muted">ここでの操作は本番に影響しません</span><span className="grow" />
      <a href={`#/apps/${appId}`} aria-current={!review}>編集</a><a href={`#/apps/${appId}/_dev`} aria-current={review}>差分と反映</a>
      <a href={`#/apps/${main}/_dev`}>ブランチ一覧</a>
    </div>
  )
}

export function DevReview({ appId }: { appId: string }) {
  const [main, id] = appId.split('@')
  const url = `/apps/${main}/dev-branches/${id}`
  const [takes, setTakes] = useState<Takes>({})
  const [busy, setBusy] = useState(false)
  const { data, error, reload } = useLoad(() => call<SchemaDiff>('POST', `${url}/diff`, { takes }), [url, takes])
  if (!data) return <Pending error={error} />
  const { changes } = data
  const run = async (fn: () => Promise<unknown>, done: string) => {
    setBusy(true)
    try { await fn(); toast(done); go(`/apps/${main}/_dev`) } catch (e) { toastError(e); await reload() } finally { setBusy(false) }
  }
  const losses = changes.flatMap(c => (c.action === 'DELETE' && c.take !== 'main' ? (c.warnings ?? []).map(w => `・${kinds[c.kind]}「${c.name}」を削除: ${w}`) : []))
  return (
    <div className="page review">
      <div className="row between"><h1>本番への変更 {changes.length}件</h1><div className="row">
        <button className="danger" disabled={busy} onClick={() => { if (confirm('この開発ブランチを破棄しますか？\nここで行った変更はすべて失われます。')) void run(() => call('DELETE', url), '破棄しました') }}>破棄</button>
        <button className="primary" disabled={busy || changes.length === 0 || data.unresolved + data.blocked > 0} onClick={() => {
          if (confirm(`${changes.length}件の変更を本番に反映しますか？${losses.length ? '\n\n' + losses.join('\n') : ''}\n\n反映中は、このアプリへの書き込みが少しの間待たされます。直前の状態は復元ポイントに保存します。`))
            void run(() => call('POST', `${url}/merge`, { fingerprint: data.fingerprint, takes }), '本番に反映しました')
        }}>本番に反映</button></div></div>
      {error !== undefined && <Pending error={error} />}
      {changes.length === 0 && <p className="muted">まだ変更がありません。左のメニューからテーブルや項目を変更してください。</p>}
      {data.unresolved > 0 && <div className="notice error">{data.unresolved}件の競合があります。ブランチの作成後に、本番でも同じ箇所が変更されました。どちらを採用するか選んでください。</div>}
      {data.blocked > 0 && <div className="notice error">反映できない理由が{data.blocked}件あります。赤字の内容を、本番のデータか開発ブランチで解消してから反映してください。</div>}
      {data.blockers?.map(x => <p className="err" key={x}>{x}</p>)}
      {changes.map(c => <ChangeCard key={c.key} change={c} takes={takes} choose={(k, t) => setTakes({ ...takes, [k]: t })} />)}
    </div>
  )
}

function ChangeCard({ change: c, takes, choose }: { change: SchemaChange; takes?: Takes; choose?: (key: string, take: 'main' | 'branch') => void }) {
  const title = c.kind === 'object' ? c.name : `${c.object} › ${c.name}`
  const pick = (key: string, take: 'main' | 'branch', text: string, name: string) => (choose
    ? <label className="check"><input type="radio" name={key} aria-label={`${name}: ${take === 'main' ? '本番' : 'ブランチ'}を採用`} checked={takes?.[key] === take} onChange={() => choose(key, take)} />{text}</label> : <>{text}</>)
  return (
    <section className={`entry row-${c.action.toLowerCase()}`} aria-label={title}>
      <header className="row"><span className="chip">{kinds[c.kind]}を{actions[c.action]}</span><strong>{title}</strong>{c.detail && <span className="muted">{c.detail}</span>}</header>
      {c.conflict === 'deleted' && <div className="err">本番で削除されたため、この変更は反映できません。{pick(c.key, 'main', '変更を取り下げる', title)}</div>}
      {c.conflict === 'changed' && <div className="err">削除しようとしている{kinds[c.kind]}が、本番で変更されました。{pick(c.key, 'main', '残す(本番に合わせる)', title)}{pick(c.key, 'branch', '削除する', title)}</div>}
      {c.props.length > 0 && <table className="plain"><thead><tr><th>設定</th><th>変更前</th><th>現在の本番</th><th>ブランチ</th></tr></thead><tbody>
        {c.props.map(p => <tr key={p.key} className={p.conflict ? 'conflict' : ''}><th>{p.name}</th><td>{p.base || <span className="muted">(空)</span>}</td>
          <td>{p.conflict ? pick(p.key, 'main', p.main || '(空)', p.name) : ''}</td><td>{p.conflict ? pick(p.key, 'branch', p.branch || '(空)', p.name) : p.branch || <span className="muted">(空)</span>}</td></tr>)}</tbody></table>}
      {c.warnings?.map(w => <p className="warn" key={w}>⚠ {w}</p>)}
      {c.blockers?.map(w => <p className="err" key={w}>✕ {w}</p>)}
    </section>
  )
}
