import { useState } from 'react'
import { call, type Choice, type Field, type FieldType, type Obj, type Schema } from './api'
import { typeLabels } from './fields'
import { Form, go, isDev, Labeled, Modal, toast, toastError } from './ui'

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
      <a href={`#/apps/${appId}/${object.id}`}>← 一覧に戻る</a>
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
      <div className="row between"><h2>項目</h2><button className="primary" onClick={() => setEditing('new')}>+ 項目を追加</button></div>
      <table className="plain"><thead><tr><th>項目名</th><th>型</th><th>制約</th><th /></tr></thead>
        <tbody>{object.fields.map((f, i) => <tr key={f.id}><td>{f.label}</td>
          <td>{typeLabels[f.type]}{f.type === 'relation' && `: ${schema.objects.find(o => o.id === f.options.targetObjectId)?.label}`}</td>
          <td>{[f.required && '必須', f.unique && '重複禁止'].filter(Boolean).join('・')}</td>
          <td className="row end"><button className="icon" aria-label={`${f.label}を上へ`} disabled={i === 0} onClick={() => move(i, -1)}>↑</button>
            <button className="icon" aria-label={`${f.label}を下へ`} disabled={i === object.fields.length - 1} onClick={() => move(i, 1)}>↓</button>
            <button onClick={() => setEditing(f)}>編集</button><button className="danger" onClick={() => remove(f)}>削除</button></td></tr>)}</tbody></table>
      {editing && <FieldForm base={base} dev={isDev(appId)} schema={schema} field={editing === 'new' ? undefined : editing} onClose={() => setEditing(undefined)} saved={reload} />}
    </div>
  )
}

/** ユーザーと参照は、ほかの型との間で値を変換できない。 */
const movable = (t: FieldType) => t !== 'user' && t !== 'relation'
const uniqueTypes: FieldType[] = ['text', 'integer', 'decimal', 'date', 'user', 'relation']

function FieldForm({ base, dev, schema, field, onClose, saved }: { base: string; dev: boolean; schema: Schema; field?: Field; onClose: () => void; saved: () => Promise<void> }) {
  const [label, setLabel] = useState(field?.label ?? '')
  const [type, setType] = useState<FieldType>(field?.type ?? 'text')
  const [required, setRequired] = useState(field?.required ?? false)
  const [unique, setUnique] = useState(field?.unique ?? false)
  const [scale, setScale] = useState(field?.options.scale ?? 2)
  const [target, setTarget] = useState(field?.options.targetObjectId ?? schema.objects[0]?.id ?? '')
  const [notify, setNotify] = useState(field?.options.notify ?? false)
  const [choices, setChoices] = useState<Choice[]>(field?.options.choices ?? [{ id: '', label: '' }])
  const fixed = !!field && !dev
  const save = async () => {
    const options = { scale, targetObjectId: target, notify, choices: choices.filter(c => c.id || c.label.trim()) }
    await call(field ? 'PUT' : 'POST', `${base}/fields${field ? '/' + field.id : ''}`, { label, type, required, unique: unique && uniqueTypes.includes(type), options })
    await saved(); onClose()
  }
  return (
    <Modal title={field ? '項目を編集' : '項目を追加'} onClose={onClose}>
      <Form submit="保存" onSubmit={save}>
        <Labeled label="項目名" required><input required autoFocus value={label} onChange={e => setLabel(e.target.value)} /></Labeled>
        <Labeled label="型" hint={!field ? undefined : !movable(field.type) ? 'この型は変更できません' : fixed ? '型の変更は開発ブランチで行えます' : '既存の値は新しい型に変換します'}><select disabled={fixed || (!!field && !movable(field.type))} value={type} onChange={e => setType(e.target.value as FieldType)}>
          {Object.entries(typeLabels).filter(([k]) => !field || k === field.type || movable(k as FieldType)).map(([k, v]) => <option key={k} value={k}>{v}</option>)}</select></Labeled>
        {type === 'decimal' && <Labeled label="小数桁数" hint={fixed ? '桁数の変更は開発ブランチで行えます' : undefined}><input type="number" min={1} max={8} disabled={fixed} value={scale} onChange={e => setScale(Number(e.target.value))} /></Labeled>}
        {type === 'relation' && <Labeled label="参照先のテーブル"><select disabled={!!field} value={target} onChange={e => setTarget(e.target.value)}>{schema.objects.map(o => <option key={o.id} value={o.id}>{o.label}</option>)}</select></Labeled>}
        {(type === 'select' || type === 'multiselect') && <fieldset><legend>選択肢</legend>{choices.map((c, i) => <div className="row" key={i}>
          <input aria-label={`選択肢${i + 1}`} value={c.label} onChange={e => setChoices(choices.map((x, j) => (j === i ? { ...x, label: e.target.value } : x)))} />
          <button type="button" className="icon" aria-label={`選択肢${i + 1}を削除`} onClick={() => setChoices(choices.filter((_, j) => j !== i))}>✕</button></div>)}
          <button type="button" onClick={() => setChoices([...choices, { id: '', label: '' }])}>+ 選択肢を追加</button></fieldset>}
        {type === 'user' && <label className="check"><input type="checkbox" checked={notify} onChange={e => setNotify(e.target.checked)} />設定された人に通知する</label>}
        {type !== 'boolean' && <label className="check"><input type="checkbox" checked={required} onChange={e => setRequired(e.target.checked)} />必須にする</label>}
        {uniqueTypes.includes(type) && <label className="check"><input type="checkbox" checked={unique} onChange={e => setUnique(e.target.checked)} />値の重複を禁止する</label>}
      </Form>
    </Modal>
  )
}
