import { useState } from 'react'
import { call, type Department, type Org, type OrgLevel, type User, get } from './api'
import { Form, Labeled, Modal, orgTree, Pending, toast, toastError, useLoad, useSession } from './ui'

export function OrgPage() {
  const { org, refreshUsers } = useSession()
  const { data: users, error } = useLoad(() => get<User[]>('/admin/users'), [])
  const [editing, setEditing] = useState<Department>()
  const [levels, setLevels] = useState(false)
  if (!users) return <Pending error={error} />
  const level = (id: string) => org.levels.findIndex(l => l.id === id)
  const add = (parent?: Department) => setEditing({ id: '', parentId: parent?.id ?? '', levelId: org.levels[parent ? level(parent.levelId) + 1 : 0]?.id ?? '', name: '' })
  const remove = async (d: Department) => {
    if (!confirm(`「${d.name}」を削除しますか?`)) return
    try { await call('DELETE', '/admin/departments/' + d.id); toast('削除しました'); refreshUsers() } catch (e) { toastError(e) }
  }
  return (
    <main className="page">
      <div className="row between"><h1>部署</h1><a href="#/admin">管理に戻る</a></div>
      <div className="row between"><p className="muted">段階: {org.levels.map(l => l.name).join(' › ')}</p>
        <div className="row"><button onClick={() => setLevels(true)}>段階を変更</button><button className="primary" onClick={() => add()}>部署を追加</button></div></div>
      {org.departments.length === 0 ? <p className="muted">部署はまだありません</p> : <table className="plain" aria-label="部署"><thead><tr><th>部署</th><th>段階</th><th className="num">所属</th><th /></tr></thead><tbody>
        {orgTree(org).map(({ d, depth }) => <tr key={d.id}><td style={{ paddingLeft: 8 + depth * 24 }}>{d.name}</td><td className="muted">{org.levels[level(d.levelId)]?.name}</td><td className="num">{users.filter(u => u.departmentId === d.id && u.active).length}人</td>
          <td className="row end">{level(d.levelId) < org.levels.length - 1 && <button onClick={() => add(d)} aria-label={`${d.name}の下に追加`}>下に追加</button>} <button onClick={() => setEditing(d)} aria-label={`${d.name}を編集`}>編集</button> <button className="danger" onClick={() => remove(d)} aria-label={`${d.name}を削除`}>削除</button></td></tr>)}</tbody></table>}
      {editing && <DepartmentForm org={org} initial={editing} onClose={() => setEditing(undefined)} saved={refreshUsers} />}
      {levels && <LevelForm initial={org.levels} onClose={() => setLevels(false)} saved={refreshUsers} />}
    </main>
  )
}

function DepartmentForm({ org, initial, onClose, saved }: { org: Org; initial: Department; onClose: () => void; saved: () => void }) {
  const [v, setV] = useState(initial)
  const at = (id: string) => org.levels.findIndex(l => l.id === id)
  const parents = orgTree(org).filter(x => at(x.d.levelId) < at(v.levelId))
  return (
    <Modal title={v.id ? '部署を編集' : '部署を追加'} onClose={onClose}>
      <Form submit="保存" onSubmit={async () => { await call(v.id ? 'PUT' : 'POST', '/admin/departments' + (v.id ? '/' + v.id : ''), v); saved(); onClose() }}>
        <Labeled label="部署名" required><input required autoFocus maxLength={100} value={v.name} onChange={e => setV({ ...v, name: e.target.value })} /></Labeled>
        <Labeled label="段階"><select value={v.levelId} onChange={e => { const levelId = e.target.value, p = org.departments.find(d => d.id === v.parentId); setV({ ...v, levelId, parentId: p && at(p.levelId) < at(levelId) ? p.id : '' }) }}>{org.levels.map(l => <option key={l.id} value={l.id}>{l.name}</option>)}</select></Labeled>
        <Labeled label="上の部署" hint={v.id ? '変更すると、下の部署も一緒に移ります' : undefined}><select value={v.parentId} onChange={e => setV({ ...v, parentId: e.target.value })}><option value="">なし(最上位)</option>{parents.map(({ d, path }) => <option key={d.id} value={d.id}>{path}</option>)}</select></Labeled>
      </Form>
    </Modal>
  )
}

function LevelForm({ initial, onClose, saved }: { initial: OrgLevel[]; onClose: () => void; saved: () => void }) {
  const [rows, setRows] = useState(() => initial.map((l, key) => ({ ...l, key })))
  const [next, setNext] = useState(initial.length)
  const insert = (i: number) => { setRows([...rows.slice(0, i), { id: '', name: '', key: next }, ...rows.slice(i)]); setNext(next + 1) }
  return (
    <Modal title="部署の段階" onClose={onClose}>
      <Form submit="保存" onSubmit={async () => { await call('PUT', '/admin/org-levels', rows.map(({ id, name }) => ({ id, name }))); saved(); onClose() }}>
        <p className="muted">上にあるものほど大きな単位です。使われている段階は削除できません。</p>
        {rows.map((r, i) => <div className="row" key={r.key}>
          <input aria-label={`段階${i + 1}`} required maxLength={100} value={r.name} onChange={e => setRows(rows.map(x => (x.key === r.key ? { ...x, name: e.target.value } : x)))} />
          <button type="button" onClick={() => insert(i)} aria-label={`${r.name}の上に追加`}>上に追加</button>
          <button type="button" className="icon" disabled={rows.length === 1} aria-label={`段階${i + 1}を削除`} onClick={() => setRows(rows.filter(x => x.key !== r.key))}>✕</button></div>)}
        <button type="button" onClick={() => insert(rows.length)}>+ 一番下に追加</button>
      </Form>
    </Modal>
  )
}
