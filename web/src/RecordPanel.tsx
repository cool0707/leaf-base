import { useEffect, useState } from 'react'
import { ApiError, call, get, type AppInfo, type Branch, type Change, type Field, type Obj, type Rec, type RecPage, type Schema, type Task, type Values } from './api'
import { publish, recordTabs, Slot } from './extensions'
import { defaultValues, Display, FieldInput, isComputed, normalize, same } from './fields'
import { TaskForm, TaskList } from './Tasks'
import { dateTime, go, isDev, message, Pending, toast, toastError, useLoad, useSession, useUserName } from './ui'

interface Props { app: AppInfo; object: Obj; schema: Schema; recordId?: string; branch?: Branch; editable: boolean; onClose: () => void; onSaved: () => void }

export function RecordPanel({ app, object, recordId, branch, editable, onClose, onSaved }: Props) {
  const param = branch ? `branch=${branch.id}` : ''
  const base = `/apps/${app.id}/objects/${object.id}/records`
  const { data, error, reload } = useLoad(async () => (recordId ? get<RecPage>(`${base}/${recordId}?${param}`) : null), [base, recordId, param])
  const [tab, setTab] = useState('detail')
  const [dirty, setDirty] = useState(false)
  const close = () => { if (!dirty || confirm('保存していない変更があります。閉じますか？')) onClose() }
  const rec = data?.records[0]
  const ready = !recordId || !!rec
  const tabs = [{ id: 'detail', label: '詳細' }, ...(rec?.action === 'CREATE' ? [] : [{ id: 'history', label: branch ? '本番の履歴' : '履歴' }]),
    ...(branch || isDev(app.id) ? [] : [{ id: 'tasks', label: 'タスク' }, ...recordTabs])]
  const custom = recordTabs.find(t => t.id === tab)
  return (
    <aside className="drawer" aria-label="レコードの詳細" onKeyDown={e => { if (e.key === 'Escape') close() }}>
      <header><h2>{recordId ? rec?.title || object.label : `${object.label}を新規作成`}</h2>
        {rec && <Slot name="record.actions" ctx={{ appId: app.id, object, record: rec }} />}
        <button className="icon" aria-label="閉じる" onClick={close}>✕</button></header>
      {recordId && <div className="tabs" role="tablist">{tabs.map(t => <button key={t.id} role="tab" aria-selected={tab === t.id} onClick={() => setTab(t.id)}>{t.label}</button>)}</div>}
      <div className="body">
        {!ready ? <Pending error={error} /> : <>
          {/* タブを移っても入力中の内容を失わないよう、隠すだけにする */}
          <div hidden={tab !== 'detail'}>
            <Editor key={`${rec?.version}${rec?.action}`} param={param} editable={editable && rec?.action !== 'DELETE'} app={app} object={object} rec={rec} branch={!!branch} refs={data?.refs ?? {}} base={base} setDirty={setDirty} reload={reload}
              saved={async id => { onSaved(); if (recordId) await reload(); else go(`/apps/${app.id}/${object.id}${branch ? '~' + branch.id : ''}/${id}`) }}
              deleted={() => { onSaved(); onClose() }} />
            {branch && rec?.action && <div className="notice change"><span>{{ CREATE: 'このブランチで追加', UPDATE: 'このブランチで変更', DELETE: 'このブランチで削除予定' }[rec.action]}</span>
              {editable && <button onClick={() => {
                if (confirm('このレコードへの変更を取り消しますか？')) call('DELETE', `/apps/${app.id}/objects/${object.id}/branches/${branch.id}/changes/${rec.id}`)
                  .then(() => { toast('変更を取り消しました'); onSaved(); if (rec.action === 'CREATE') onClose(); else return reload() }).catch(toastError)
              }}>変更を取り消す</button>}</div>}
          </div>
          {rec && tab === 'history' && <History key={rec.version} url={`${base}/${rec.id}/history`} object={object} refs={data?.refs ?? {}} />}
          {rec && tab === 'tasks' && <RecordTasks app={app} object={object} rec={rec} url={`${base}/${rec.id}/tasks`} />}
          {rec && custom?.render({ appId: app.id, object, record: rec })}
        </>}
      </div>
    </aside>
  )
}

function Editor({ app, object, rec, refs, base, param, editable, setDirty, reload, saved, deleted, branch }: {
  app: AppInfo; object: Obj; rec?: Rec; refs: Record<string, string>; base: string; param: string; editable: boolean
  setDirty: (d: boolean) => void; reload: () => Promise<void>; saved: (id: string) => Promise<void>; deleted: () => void; branch: boolean
}) {
  const { me } = useSession()
  const [initial] = useState<Values>(() => rec?.values ?? defaultValues(object.fields, me.id))
  const [values, setValues] = useState<Values>(initial)
  const [errors, setErrors] = useState<Record<string, string>>({})
  const [failure, setFailure] = useState<unknown>()
  const [busy, setBusy] = useState(false)
  const changed = object.fields.filter(f => !isComputed(f) && !same(values[f.id], initial[f.id]) && !(f.type === 'boolean' && !values[f.id] && !initial[f.id]))
  const dirty = changed.length > 0
  useEffect(() => { setDirty(dirty) }, [dirty, setDirty])
  useEffect(() => { void publish('record.show', { appId: app.id, object, record: rec }) }, [app.id, object, rec])
  const nameOf = useUserName()

  const save = async () => {
    setBusy(true); setErrors({}); setFailure(undefined)
    try {
      // 新規のときは、見えている初期値も(消したことも含めて)そのまま送る
      const sent = rec ? changed : object.fields.filter(f => !f.readOnly && (changed.includes(f) || f.id in initial))
      const payload: Values = Object.fromEntries(sent.map(f => [f.id, normalize(values[f.id])]))
      const e = await publish('record.beforeSave', { appId: app.id, object, record: rec, values: payload, errors: {} })
      if (Object.keys(e.errors).length) throw new ApiError('invalid', '入力内容を確認してください', e.errors)
      const id = rec ? (await call('PATCH', `${base}/${rec.id}?${param}`, { version: rec.version, values: e.values }), rec.id)
        : (await call<{ id: string }>('POST', `${base}?${param}`, { values: e.values })).id
      toast('保存しました'); setDirty(false)
      void publish('record.afterSave', { appId: app.id, object, recordId: id })
      await saved(id)
    } catch (e) {
      setFailure(e)
      if (e instanceof ApiError) setErrors(e.fields)
    } finally { setBusy(false) }
  }
  /** 自動で入る値が、これから決まるときの説明。 */
  const pending = (f: Field) => {
    const every = f.options.auto!.on === 'save'
    if (branch) return (!rec || rec.action === 'CREATE' || (every && (dirty || rec.action === 'UPDATE'))) && ' 本番に反映すると自動で入ります'
    return (!rec || (every && dirty)) && ' 保存すると自動で入ります'
  }
  const change = (id: string, v: Values[string]) => {
    const next = { ...values, [id]: v }
    setValues(next)
    void publish('record.change', { appId: app.id, object, fieldId: id, values: next }).then(e => setValues({ ...e.values }))
  }
  return (
    <form className="stack" onSubmit={e => { e.preventDefault(); void save() }}>
      {object.fields.length === 0 && <p className="muted">項目がありません</p>}
      {object.fields.map(f => <div className="field" key={f.id}><span>{f.label}{f.required && <em className="req">必須</em>}</span>
        {f.type === 'formula' ? <div className="readonly"><Display field={f} value={values[f.id]} refs={refs} />{editable && (dirty || !rec) && <small className="muted"> 保存すると計算します</small>}</div>
          : f.options.auto ? <div className="readonly"><Display field={f} value={values[f.id]} refs={refs} />{pending(f) && <small className="muted">{pending(f)}</small>}</div>
          : editable && !f.readOnly ? <FieldInput appId={app.id} field={f} value={values[f.id]} refs={refs} invalid={!!errors[f.id]} onChange={v => change(f.id, v)} />
          : <div className="readonly"><Display field={f} value={values[f.id]} refs={refs} />{editable && <small className="muted"> 編集する権限がありません</small>}</div>}
        {errors[f.id] && <small className="err" role="alert">{errors[f.id]}</small>}</div>)}
      {rec && <small className="muted">作成 {dateTime(rec.createdAt)} {nameOf(rec.createdBy)}<br />更新 {dateTime(rec.updatedAt)} {nameOf(rec.updatedBy)}</small>}
      {failure !== undefined && <div className="notice error" role="alert">{message(failure)}
        {failure instanceof ApiError && failure.code === 'conflict' && rec && <button type="button" onClick={() => { if (confirm('入力中の変更を破棄して、最新の内容を読み込みますか？')) void reload() }}>最新を読み込む</button>}</div>}
      {editable && <div className="row end">
        {rec && <button type="button" className="danger" onClick={() => {
          if (confirm('このレコードを削除しますか？')) call('DELETE', `${base}/${rec.id}?version=${rec.version}&${param}`).then(() => { toast('削除しました'); deleted() }, toastError)
        }}>削除</button>}
        <button className="primary" disabled={busy || (!!rec && !dirty)}>保存</button></div>}
    </form>
  )
}

const actions: Record<string, string> = { CREATE: '作成', UPDATE: '更新', DELETE: '削除' }

function History({ url, object, refs }: { url: string; object: Obj; refs: Record<string, string> }) {
  const { data, error } = useLoad(() => get<Change[]>(url), [url])
  const nameOf = useUserName()
  if (!data) return <Pending error={error} />
  return <ol className="history">{data.map(c => <li key={c.seq}><strong>{actions[c.action]}</strong> {nameOf(c.actorId)}{c.branch && <span className="chip">ブランチ: {c.branch}</span>} <small className="muted">{dateTime(c.createdAt)}</small>
    <ul>{object.fields.filter(f => c.changes[f.id]).map(f => <li key={f.id}>{f.label}: {c.action === 'UPDATE' && <><del><Display field={f} value={c.changes[f.id]!.old ?? null} refs={refs} /></del> → </>}
      <Display field={f} value={c.changes[f.id]!.new} refs={refs} /></li>)}</ul></li>)}</ol>
}

function RecordTasks({ app, object, rec, url }: { app: AppInfo; object: Obj; rec: Rec; url: string }) {
  const { data, error, reload } = useLoad(() => get<Task[]>(url), [url])
  const [adding, setAdding] = useState(false)
  if (!data) return <Pending error={error} />
  return <>
    <TaskList tasks={data} reload={reload} />
    <button onClick={() => setAdding(true)}>+ タスクを追加</button>
    {adding && <TaskForm target={{ appId: app.id, targetObjectId: object.id, targetRecordId: rec.id }} onClose={() => setAdding(false)} saved={reload} />}
  </>
}
