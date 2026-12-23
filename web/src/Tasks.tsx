import { useState } from 'react'
import { call, get, type Task } from './api'
import { Form, Labeled, Modal, Pending, toastError, useLoad, useSession, useUserName } from './ui'

const statuses: Record<string, string> = { todo: '未着手', in_progress: '進行中', done: '完了' }
const priorities: Record<string, string> = { high: '高', normal: '中', low: '低' }

export function Tasks() {
  const { data, error, reload } = useLoad(() => get<Task[]>('/tasks'), [])
  const { me } = useSession()
  const [adding, setAdding] = useState(false)
  if (!data) return <Pending error={error} />
  const mine = data.filter(t => t.assigneeId === me.id)
  return (
    <main className="page">
      <div className="row between"><h1>タスク</h1><button className="primary" onClick={() => setAdding(true)}>タスクを追加</button></div>
      <h2>自分の担当</h2><TaskList tasks={mine} reload={reload} />
      <h2>自分が作成</h2><TaskList tasks={data.filter(t => !mine.includes(t))} reload={reload} />
      {adding && <TaskForm onClose={() => setAdding(false)} saved={reload} />}
    </main>
  )
}

export function TaskList({ tasks, reload }: { tasks: Task[]; reload: () => Promise<void> }) {
  const { me } = useSession()
  const nameOf = useUserName()
  const [editing, setEditing] = useState<Task>()
  const now = new Date()
  const today = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`
  const editable = (t: Task) => t.createdBy === me.id || t.assigneeId === me.id || me.permissions.some(p => p.action === 'system.admin')
  if (tasks.length === 0) return <p className="muted">タスクはありません</p>
  return <>
    <ul className="tasks">{tasks.map(t => <li key={t.id} className={t.status}>
      <select aria-label={`${t.title}の状態`} value={t.status} disabled={!editable(t)} onChange={e => call('PUT', `/tasks/${t.id}`, { ...t, status: e.target.value }).then(reload, toastError)}>
        {Object.entries(statuses).map(([k, v]) => <option key={k} value={k}>{v}</option>)}</select>
      <button className="link" disabled={!editable(t)} onClick={() => setEditing(t)}>{t.title}</button>
      {t.priority === 'high' && <span className="chip hot">優先</span>}
      <span className="grow" />
      {t.dueDate && <span className={t.dueDate < today && t.status !== 'done' ? 'err' : 'muted'}>{t.dueDate}</span>}
      <span>{nameOf(t.assigneeId)}</span>
      {t.appId && <a href={`#/apps/${t.appId}/${t.targetObjectId}/${t.targetRecordId}`}>レコード</a>}
    </li>)}</ul>
    {editing && <TaskForm task={editing} onClose={() => setEditing(undefined)} saved={reload} />}
  </>
}

export function TaskForm({ task, target, onClose, saved }: { task?: Task; target?: Partial<Task>; onClose: () => void; saved: () => Promise<void> }) {
  const { me, users } = useSession()
  const [v, setV] = useState<Partial<Task>>(task ?? { title: '', description: '', status: 'todo', priority: 'normal', assigneeId: me.id, dueDate: null, ...target })
  const set = (k: keyof Task) => (e: { target: { value: string } }) => setV({ ...v, [k]: e.target.value })
  return (
    <Modal title={task ? 'タスクを編集' : 'タスクを追加'} onClose={onClose}>
      <Form submit="保存" onSubmit={async () => { await call(task ? 'PUT' : 'POST', task ? `/tasks/${task.id}` : '/tasks', v); await saved(); onClose() }}
        extra={task && <button type="button" className="danger" onClick={() => { if (confirm('このタスクを削除しますか？')) call('DELETE', `/tasks/${task.id}`).then(saved).then(onClose, toastError) }}>削除</button>}>
        <Labeled label="タスク名" required><input required autoFocus value={v.title} onChange={set('title')} /></Labeled>
        <Labeled label="説明"><textarea rows={3} value={v.description} onChange={set('description')} /></Labeled>
        <div className="row">
          <Labeled label="担当者"><select value={v.assigneeId ?? ''} onChange={set('assigneeId')}><option value="">未定</option>{users.filter(u => u.active || u.id === v.assigneeId).map(u => <option key={u.id} value={u.id}>{u.displayName}</option>)}</select></Labeled>
          <Labeled label="期日"><input type="date" value={v.dueDate ?? ''} onChange={set('dueDate')} /></Labeled>
          <Labeled label="優先度"><select value={v.priority} onChange={set('priority')}>{Object.entries(priorities).map(([k, l]) => <option key={k} value={k}>{l}</option>)}</select></Labeled>
        </div>
      </Form>
    </Modal>
  )
}
