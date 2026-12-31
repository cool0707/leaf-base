import { useMemo, useState, type ReactNode } from 'react'
import { call, get, type AppInfo, type Branch, type Diff, type DiffCell, type DiffEntry, type Field, type Filter, type Obj, type Schema, type Value } from './api'
import { Display, FieldInput, isComputed, isNumeric } from './fields'
import { Grid } from './Grid'
import { BackLink, BranchContext, dateTime, Form, go, Labeled, Modal, Pending, toast, toastError, useLoad, useSession, UserName, useUserName } from './ui'

const statuses = { draft: '下書き', in_review: 'レビュー中', merged: '反映済み', discarded: '破棄' }
const actionLabels = { CREATE: '追加', UPDATE: '変更', DELETE: '削除' }
const counts = (b: Branch) => `追加 ${b.creates} / 変更 ${b.updates} / 削除 ${b.deletes}`
const isOpen = (b: Branch) => b.status === 'draft' || b.status === 'in_review'

export function BranchList({ app, object }: { app: AppInfo; object: Obj }) {
  const base = `/apps/${app.id}/objects/${object.id}/branches`
  const { data, error } = useLoad(() => get<Branch[]>(base), [base])
  const [creating, setCreating] = useState(false)
  const [name, setName] = useState('')
  const canDraft = app.canDraft && !object.readOnly
  const link = (id: string) => `/apps/${app.id}/${object.id}~${id}`
  if (!data) return <Pending error={error} />
  return (
    <div className="page">
      <BackLink to={`/apps/${app.id}/${object.id}`} label="一覧に戻る" />
      <div className="row between"><h1>{object.label}のデータブランチ</h1>{canDraft && <button className="primary" onClick={() => setCreating(true)}>+ ブランチを作成</button>}</div>
      <p className="muted">本番のデータを変えずに、まとめて下書き・確認してから反映できます。</p>
      {data.length > 0 && <table className="plain"><thead><tr><th>名前</th><th>状態</th><th>変更</th><th>作成</th></tr></thead><tbody>
        {data.map(b => <tr key={b.id}><td><a href={'#' + link(b.id) + (isOpen(b) ? '' : '/review')}>{b.name}</a></td><td><span className="chip">{statuses[b.status]}</span></td>
          <td>{counts(b)}</td><td><UserName id={b.createdBy} /> <small className="muted">{dateTime(b.createdAt)}</small></td></tr>)}</tbody></table>}
      {creating && <Modal title="ブランチを作成" onClose={() => setCreating(false)}>
        <Form submit="作成" onSubmit={async () => go(link((await call<{ id: string }>('POST', base, { name })).id))}>
          <Labeled label="ブランチ名" required hint="例: 4月の価格改定"><input required autoFocus value={name} onChange={e => setName(e.target.value)} /></Labeled>
        </Form></Modal>}
    </div>
  )
}

export function BranchPage({ app, object, schema, branchId, sub, reloadSchema }: { app: AppInfo; object: Obj; schema: Schema; branchId: string; sub?: string; reloadSchema: () => Promise<void> }) {
  const url = `/apps/${app.id}/objects/${object.id}/branches`
  const { data, error, reload } = useLoad(async () => {
    const b = (await get<Branch[]>(url)).find(x => x.id === branchId)
    if (!b) throw new Error('ブランチが見つかりません')
    return b
  }, [url, branchId])
  const ctx = useMemo(() => ({ objectId: object.id, branchId }), [object.id, branchId])
  if (!data) return <Pending error={error} />
  const review = sub === 'review' || !isOpen(data)
  const path = `/apps/${app.id}/${object.id}`
  return (
    <BranchContext value={ctx}>
      <div className="branchbar">
        <BackLink to={path} label="本番に戻る" />
        <strong>ブランチ: {data.name}</strong><span className="chip">{statuses[data.status]}</span><span>{counts(data)}</span><span className="grow" />
        {isOpen(data) && <a href={`#${path}~${branchId}`} aria-current={!review}>データ</a>}
        <a href={`#${path}~${branchId}/review`} aria-current={review}>差分と反映</a>
        <a href={`#${path}/branches`}>ブランチ一覧</a>
      </div>
      {review ? <Review app={app} object={object} url={`${url}/${branchId}`} changed={reload} />
        : <Grid app={app} object={object} schema={schema} recordId={sub} reloadSchema={reloadSchema} branch={data} onChanged={() => void reload()} />}
    </BranchContext>
  )
}

const PAGE = 100
type Take = 'main' | 'branch'

function Review({ app, object, url, changed }: { app: AppInfo; object: Obj; url: string; changed: () => Promise<void> }) {
  const { me } = useSession()
  const nameOf = useUserName()
  const [offset, setOffset] = useState(0)
  const [takes, setTakes] = useState<Record<string, Record<string, Take>>>({})
  const [busy, setBusy] = useState(false)
  const { data, error, reload } = useLoad(() => get<Diff>(`${url}/diff?limit=${PAGE}&offset=${offset}`), [url, offset])
  if (!data) return <Pending error={error} />
  const { branch: b, entries, refs } = data
  const canDraft = app.canDraft && !object.readOnly
  const conflicts = entries.filter(e => e.conflict && !e.locked)
  const canResolve = b.status === 'draft' ? canDraft : b.status === 'in_review' && app.canMerge
  const keys = (e: DiffEntry) => (e.conflict === 'cells' ? e.cells.filter(c => c.conflict).map(c => c.fieldId) : [''])
  const decided = conflicts.filter(e => keys(e).every(k => takes[e.recordId]?.[k]))
  const act = async (fn: () => Promise<unknown>, done: string) => {
    setBusy(true)
    try { await fn(); toast(done); setTakes({}); setOffset(0) } catch (e) { toastError(e) }
    await Promise.all([reload(), changed()])
    setBusy(false)
  }
  const setStatus = (status: string, done: string) => act(() => call('PUT', `${url}/status`, { status, version: b.version }), done)
  const choose = (id: string, key: string, take: Take) => setTakes(t => ({ ...t, [id]: { ...t[id], [key]: take } }))
  const chooseAll = (take: Take) => setTakes(Object.fromEntries(conflicts.map(e =>
    [e.recordId, Object.fromEntries(keys(e).map(k => [k, e.conflict === 'deleted' ? 'main' : take]))])))
  const autos = object.fields.filter(f => f.options.auto)
  const blocked = data.conflicts + data.problems > 0
  return (
    <div className="page review">
      <div className="row between"><h1>変更 {data.total.toLocaleString()}件</h1>
        <div className="row">
          {isOpen(b) && (app.canMerge || (b.createdBy === me.id && canDraft)) && <button className="danger" disabled={busy} onClick={() => { if (confirm(`ブランチ「${b.name}」を破棄しますか？\nこのブランチの変更は反映できなくなります。`)) void setStatus('discarded', '破棄しました') }}>破棄</button>}
          {b.status === 'draft' && canDraft && <button className="primary" disabled={busy || data.total === 0} onClick={() => setStatus('in_review', 'レビューを依頼しました')}>レビューを依頼</button>}
          {b.status === 'in_review' && (canDraft || app.canMerge) && <button disabled={busy} onClick={() => setStatus('draft', '下書きに戻しました')}>下書きに戻す</button>}
          {b.status === 'in_review' && app.canMerge && <button className="primary" disabled={busy || blocked || data.hidden > 0} onClick={() => {
            if (confirm(`${data.total.toLocaleString()}件の変更を本番に反映しますか？`)) void act(() => call('POST', `${url}/merge`, { version: b.version }), '本番に反映しました')
          }}>本番に反映</button>}
        </div></div>
      {b.closedAt && <p className="muted">{dateTime(b.closedAt)} に{nameOf(b.closedBy)}が{b.status === 'merged' ? '本番へ反映' : '破棄'}しました</p>}
      {b.status === 'in_review' && !app.canMerge && <p className="muted">承認者の確認を待っています。内容を直すには下書きに戻してください。</p>}
      {b.status === 'in_review' && app.canMerge && data.hidden > 0 && <div className="notice error">閲覧権限のない項目の変更が{data.hidden}件に含まれているため、反映できません。すべての項目を見られる人が反映してください。</div>}
      {data.conflicts > 0 && <div className="notice error"><span>{data.conflicts}件の競合があります。ブランチの作成後に、本番でも同じ内容が変更されました。{canResolve ? '採用する値を選んでください。' : ''}</span>
        {canResolve && conflicts.length > 0 && <span className="row"><button onClick={() => chooseAll('main')}>すべて本番</button><button onClick={() => chooseAll('branch')}>すべてブランチ</button>
          <button className="primary" disabled={busy || decided.length === 0} onClick={() => act(() => call('POST', `${url}/resolve`, { seq: data.seq, records: decided.map(e => ({ recordId: e.recordId, take: takes[e.recordId] })) }), '競合を解消しました')}>選んだ{decided.length}件を確定</button></span>}</div>}
      {data.problems > 0 && <div className="notice error">本番に反映できない変更が{data.problems}件あります。{b.status === 'in_review' ? '下書きに戻して修正してください。' : '修正してください。'}</div>}
      {data.total === 0 && <p className="muted">まだ変更がありません</p>}
      {isOpen(b) && data.total > 0 && autos.length > 0 && <p className="muted">自動で入る項目(「{autos.map(f => f.label).join('」「')}」)の値は、本番に反映するときに決まります。</p>}
      {entries.map(e => <EntryCard key={e.recordId} entry={e} object={object} refs={refs} take={takes[e.recordId]} choose={canResolve && !e.locked ? (k, t) => choose(e.recordId, k, t) : undefined}
        href={isOpen(b) && e.conflict !== 'deleted' ? `#/apps/${app.id}/${object.id}~${b.id}/${e.recordId}` : undefined}
        revert={b.status === 'draft' && canDraft ? () => { if (confirm('このレコードへの変更を取り消しますか？')) void act(() => call('DELETE', `${url}/changes/${e.recordId}`), '変更を取り消しました') } : undefined} />)}
      {data.total > PAGE && <div className="pager"><span>{offset + 1}〜{Math.min(offset + PAGE, data.total)}件目</span><button disabled={offset === 0} onClick={() => setOffset(offset - PAGE)}>前へ</button>
        <button disabled={offset + PAGE >= data.total} onClick={() => setOffset(offset + PAGE)}>次へ</button></div>}
    </div>
  )
}

function EntryCard({ entry: e, object, refs, take, choose, href, revert }: {
  entry: DiffEntry; object: Obj; refs: Record<string, string>; take?: Record<string, Take>
  choose?: (key: string, t: Take) => void; href?: string; revert?: () => void
}) {
  const field = (id: string) => object.fields.find(f => f.id === id)
  const show = (f: Field, v: Value) => <Display field={f} value={v ?? null} refs={refs} />
  const empty = (v: Value) => v === null || v === undefined || v === ''
  const pick = (key: string, t: Take, label: ReactNode, name: string) => choose
    ? <label className="check"><input type="radio" name={`${e.recordId}/${key}`} aria-label={`${name}: ${t === 'main' ? '本番' : 'ブランチ'}を採用`} checked={take?.[key] === t} onChange={() => choose(key, t)} />{label}</label> : label
  const row = (c: DiffCell) => {
    const f = field(c.fieldId)
    if (!f) return null
    const changedInMain = JSON.stringify(c.base) !== JSON.stringify(c.main)
    return <tr key={c.fieldId} className={c.conflict ? 'conflict' : ''}><th>{f.label}</th>
      <td>{e.action !== 'CREATE' && (empty(c.base) ? <span className="muted">(空)</span> : show(f, c.base))}</td>
      <td>{c.conflict ? pick(c.fieldId, 'main', <>{empty(c.main) ? '(空)' : show(f, c.main)}</>, f.label) : changedInMain && e.conflict !== 'deleted' ? <>{empty(c.main) ? '(空)' : show(f, c.main)}</> : ''}</td>
      <td>{e.action !== 'DELETE' && (c.conflict ? pick(c.fieldId, 'branch', <>{empty(c.branch) ? '(空)' : show(f, c.branch)}</>, f.label) : empty(c.branch) ? <span className="muted">(空)</span> : show(f, c.branch))}
        {c.problem && <div className="err">{c.problem}</div>}</td></tr>
  }
  return (
    <section className={`entry row-${e.action.toLowerCase()}`} aria-label={e.title || '無題'}>
      <header className="row"><span className="chip">{actionLabels[e.action]}</span><strong>{href ? <a href={href}>{e.title || '(無題)'}</a> : e.title || '(無題)'}</strong><span className="grow" />
        {revert && <button onClick={revert}>取り消す</button>}</header>
      {e.hidden && <p className="muted">閲覧権限のない項目の変更も含まれています。</p>}
      {e.problem && <p className="err">{e.problem}</p>}
      {e.conflict === 'deleted' && <div className="err">本番で削除されたため、この変更は反映できません。{pick('', 'main', '変更を取り下げる', '削除')}</div>}
      {e.conflict === 'changed' && <div className="err">削除しようとしているレコードが、本番で変更されました。{pick('', 'main', '残す(本番に合わせる)', '削除')}{pick('', 'branch', '削除する', '削除')}</div>}
      {e.cells.length > 0 && <table className="plain"><thead><tr><th>項目</th><th>変更前</th><th>現在の本番</th><th>ブランチ</th></tr></thead><tbody>{e.cells.map(row)}</tbody></table>}
    </section>
  )
}

export function BulkEdit({ url, appId, object, filters, search, total, onClose, done }: {
  url: string; appId: string; object: Obj; filters: Filter[]; search: string; total: number; onClose: () => void; done: () => void
}) {
  const fields = object.fields.filter(f => !f.unique && !f.readOnly && !isComputed(f))
  const [fieldId, setField] = useState(fields[0]?.id ?? '')
  const [op, setOp] = useState('set')
  const [value, setValue] = useState<Value>(null)
  const field = fields.find(f => f.id === fieldId)
  const operand: Field | undefined = field && op === 'percent' ? { ...field, type: 'decimal' } : field
  return (
    <Modal title="一括編集" onClose={onClose}>
      <p>{filters.length || search ? '現在の条件に合う' : '全'} <strong>{total.toLocaleString()}件</strong> を変更します。本番には反映されません。</p>
      <Form submit="変更する" onSubmit={async () => {
        const { changed } = await call<{ changed: number }>('POST', url, { filters, search, fieldId, op, value: value ?? null })
        toast(`${changed.toLocaleString()}件を変更しました`); done(); onClose()
      }}>
        <Labeled label="項目"><select value={fieldId} onChange={e => { setField(e.target.value); setOp('set'); setValue(null) }}>{fields.map(f => <option key={f.id} value={f.id}>{f.label}</option>)}</select></Labeled>
        {field && isNumeric(field.type) && <Labeled label="方法" hint={op === 'percent' ? '10 で10%増、-10 で10%減。端数は四捨五入します' : undefined}><select value={op} onChange={e => { setOp(e.target.value); setValue(null) }}>
          <option value="set">値を入れる</option><option value="add">加算する(マイナスで減算)</option><option value="percent">割合で増減する(%)</option></select></Labeled>}
        {operand && <div className="field"><span>{op === 'set' ? '新しい値' : op === 'add' ? '加える値' : '割合(%)'}</span><FieldInput key={fieldId + op} appId={appId} field={operand} value={value} refs={{}} onChange={setValue} />
          {op === 'set' && operand.type !== 'boolean' && <small className="muted">空のままにすると、値を消します</small>}</div>}
      </Form>
    </Modal>
  )
}
