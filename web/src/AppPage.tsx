import { useState, type ReactNode } from 'react'
import { AccessPage } from './Access'
import { call, get, type AppInfo, type Schema } from './api'
import { BranchList, BranchPage } from './Branches'
import { DevBar, DevList, DevReview } from './DevBranches'
import { Grid } from './Grid'
import { SchemaEditor } from './SchemaEditor'
import { ColorPicker, useKeyColor } from './theme'
import { Form, go, isDev, Labeled, Modal, Pending, toast, toastError, useLoad } from './ui'

export function AppPage({ appId, objectId: target, sub }: { appId: string; objectId?: string; sub?: string }) {
  const [objectId, branchId] = (target ?? '').split('~') // ブランチは「テーブルID~ブランチID」で表す
  const { data, error, reload } = useLoad(async () => {
    const [apps, schema] = await Promise.all([get<AppInfo[]>('/apps'), get<Schema>(`/apps/${appId}/schema`)])
    const app = apps.find(a => a.id === appId.split('@')[0])
    if (!app) throw new Error('アプリが見つかりません')
    return { app: { ...app, id: appId }, schema }
  }, [appId])
  const [dialog, setDialog] = useState<'object' | 'app'>()
  const [preview, setPreview] = useState<string>() // アプリの設定で選んでいる途中の色
  useKeyColor(appId, data?.app.color, preview)
  if (!data) return <Pending error={error} />
  const { app, schema } = data
  const dev = isDev(appId)
  const object = objectId === '_dev' ? undefined : objectId ? schema.objects.find(o => o.id === objectId) : schema.objects[0]
  return (
    <div className="app">
      <aside>
        <div className="row between"><h2>{app.name}</h2>{app.canManage && !dev && <button className="icon" title="アプリの設定" aria-label="アプリの設定" onClick={() => setDialog('app')}>⚙</button>}</div>
        <nav>{schema.objects.map(o => <a key={o.id} href={`#/apps/${appId}/${o.id}`} aria-current={o === object ? 'page' : undefined}>{o.label}</a>)}</nav>
        {app.canManage && <button onClick={() => setDialog('object')}>+ テーブルを追加</button>}
        {app.canManage && !dev && <a className="devlink" href={`#/apps/${appId}/_dev`} aria-current={objectId === '_dev' ? 'page' : undefined}>開発ブランチ</a>}
      </aside>
      <main>
        {dev && <DevBar appId={appId} review={objectId === '_dev'} />}
        {objectId === '_dev' && app.canManage ? (dev ? <DevReview key={appId} appId={appId} /> : <DevList appId={appId} restored={reload} />)
          : !object ? <div className="empty">{objectId ? 'テーブルが見つかりません' : app.canManage ? '「テーブルを追加」から始めてください' : '見られるテーブルがありません'}</div>
          : sub === 'settings' && app.canManage ? <SchemaEditor key={object.id} appId={appId} object={object} schema={schema} reload={reload} />
            : sub === 'access' && app.canManage && !dev ? <AccessPage key={object.id} appId={appId} object={object} />
            : branchId ? <BranchPage key={branchId} app={app} object={object} schema={schema} branchId={branchId} sub={sub} reloadSchema={reload} />
              : sub === 'branches' ? <BranchList key={object.id} app={app} object={object} />
                : <Grid key={object.id} app={app} object={object} schema={schema} recordId={sub === 'settings' || sub === 'access' ? undefined : sub} reloadSchema={reload} />}
      </main>
      {dialog === 'object' && <NameModal title="テーブルを追加" label="テーブル名" onClose={() => setDialog(undefined)} save={async (label, description) => {
        const { id } = await call<{ id: string }>('POST', `/apps/${appId}/objects`, { label, description })
        await reload(); go(`/apps/${appId}/${id}/settings`)
      }} />}
      {dialog === 'app' && <NameModal title="アプリの設定" label="アプリ名" name={app.name} description={app.description} onClose={() => { setDialog(undefined); setPreview(undefined) }}
        extra={<ColorPicker value={preview ?? app.color} onChange={setPreview} />}
        save={async (name, description) => { await call('PUT', `/apps/${appId}`, { name, description, color: preview ?? app.color }); await reload(); toast('保存しました') }}
        remove={() => {
          if (confirm(`アプリ「${app.name}」を削除しますか？\n画面からは利用できなくなります。`))
            call('DELETE', `/apps/${appId}`).then(() => go('/'), toastError)
        }} />}
    </div>
  )
}

function NameModal(p: { title: string; label: string; name?: string; description?: string; onClose: () => void; save: (name: string, description: string) => Promise<void>; remove?: () => void; extra?: ReactNode }) {
  const [name, setName] = useState(p.name ?? '')
  const [description, setDescription] = useState(p.description ?? '')
  return (
    <Modal title={p.title} onClose={p.onClose}>
      <Form submit="保存" onSubmit={async () => { await p.save(name, description); p.onClose() }}
        extra={p.remove && <button type="button" className="danger" onClick={p.remove}>削除</button>}>
        <Labeled label={p.label} required><input required autoFocus value={name} onChange={e => setName(e.target.value)} /></Labeled>
        <Labeled label="説明"><input value={description} onChange={e => setDescription(e.target.value)} /></Labeled>
        {p.extra}
      </Form>
    </Modal>
  )
}
