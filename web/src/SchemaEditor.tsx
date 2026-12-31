import { useState } from 'react'
import { call, type Field, type Obj, type Schema } from './api'
import { FieldForm, FieldSummary } from './FieldForm'
import { typeLabels } from './fields'
import { BackLink, Form, go, isDev, Labeled, toast, toastError } from './ui'

export function SchemaEditor({ appId, object, schema, reload }: { appId: string; object: Obj; schema: Schema; reload: () => Promise<void> }) {
  const base = `/apps/${appId}/objects/${object.id}`
  const [editing, setEditing] = useState<Field | 'new'>()
  const [label, setLabel] = useState(object.label)
  const [description, setDescription] = useState(object.description)
  const [titleFieldId, setTitle] = useState(object.titleFieldId)
  const move = (i: number, d: number) => {
    const ids = object.fields.map(f => f.id)
    ;[ids[i], ids[i + d]] = [ids[i + d]!, ids[i]!]
    call('PUT', `${base}/field-order`, ids).then(reload, toastError)
  }
  const remove = (f: Field) => {
    if (confirm(`項目「${f.label}」を削除しますか？\n全レコードのこの項目の値が失われ、元に戻せません。`)) call('DELETE', `${base}/fields/${f.id}`).then(reload, toastError)
  }
  return (
    <div className="page">
      <BackLink to={`/apps/${appId}/${object.id}`} label="一覧に戻る" />
      <h1>{object.label}の設定</h1>
      <Form submit="保存" onSubmit={async () => { await call('PUT', base, { label, description, titleFieldId }); await reload(); toast('保存しました') }}
        extra={<button type="button" className="danger" onClick={() => {
          if (confirm(`テーブル「${object.label}」を削除しますか？\n全レコードが失われ、元に戻せません。`)) call('DELETE', base).then(async () => { go(`/apps/${appId}`); await reload() }).catch(toastError)
        }}>テーブルを削除</button>}>
        <div className="row">
          <Labeled label="テーブル名" required><input required value={label} onChange={e => setLabel(e.target.value)} /></Labeled>
          <Labeled label="説明"><input value={description} onChange={e => setDescription(e.target.value)} /></Labeled>
          <Labeled label="見出しの項目"><select value={titleFieldId} onChange={e => setTitle(e.target.value)}><option value="">自動(最初の文字列)</option>{object.fields.filter(f => f.type === 'text').map(f => <option key={f.id} value={f.id}>{f.label}</option>)}</select></Labeled>
        </div>
      </Form>
      <div className="row between"><h2>項目</h2><span className="row">{!isDev(appId) && <button onClick={() => go(`/apps/${appId}/${object.id}/access`)}>権限を設定</button>}<button className="primary" onClick={() => setEditing('new')}>+ 項目を追加</button></span></div>
      <table className="plain"><thead><tr><th>項目名</th><th>型</th><th>設定</th><th /></tr></thead>
        <tbody>{object.fields.map((f, i) => <tr key={f.id}><td>{f.label}</td>
          <td>{typeLabels[f.type]}{f.type === 'relation' && `: ${schema.objects.find(o => o.id === f.options.targetObjectId)?.label}`}</td>
          <td><FieldSummary field={f} fields={object.fields} /></td>
          <td className="row end"><button className="icon" aria-label={`${f.label}を上へ`} disabled={i === 0} onClick={() => move(i, -1)}>↑</button>
            <button className="icon" aria-label={`${f.label}を下へ`} disabled={i === object.fields.length - 1} onClick={() => move(i, 1)}>↓</button>
            <button onClick={() => setEditing(f)}>編集</button><button className="danger" onClick={() => remove(f)}>削除</button></td></tr>)}</tbody></table>
      {object.fields.length === 0 && <p className="muted">項目はまだありません。「+ 項目を追加」から作成してください。</p>}
      {editing && <FieldForm base={base} object={object} dev={isDev(appId)} schema={schema} field={editing === 'new' ? undefined : editing} onClose={() => setEditing(undefined)} saved={reload} />}
    </div>
  )
}
