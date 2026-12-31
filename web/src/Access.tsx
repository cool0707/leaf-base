import { useState } from 'react'
import { call, get, type AccessRule, type AccessSettings, type Field, type Obj } from './api'
import { isComputed, typeLabels } from './fields'
import { BackLink, Pending, toast, toastError, useLoad } from './ui'

type Level = 'read' | 'write'
/** 対象(空文字はテーブル全体)ごとの設定。ないものは制限なし。 */
type Rules = Record<string, Record<string, Level>>

const strongest: [string, string][] = [['record.write', '編集'], ['branch.write', 'ブランチで編集'], ['branch.merge', 'ブランチの承認'], ['record.read', '閲覧']]

/** テーブルと項目ごとに、使えるロールを決める画面。 */
export function AccessPage({ appId, object }: { appId: string; object: Obj }) {
  const { data, error, reload } = useLoad(() => get<AccessSettings>(`/apps/${appId}/access`), [appId])
  if (!data) return <Pending error={error} />
  const rules: Rules = Object.fromEntries(data.rules.filter(r => r.objectId === object.id && (!r.fieldId || object.fields.some(f => f.id === r.fieldId))).map(r => [r.fieldId, r.grants]))
  return <Editor key={JSON.stringify(rules)} {...{ appId, object, roles: data.roles, initial: rules }} saved={reload} />
}

function Editor({ appId, object, roles: all, initial, saved }: { appId: string; object: Obj; roles: AccessSettings['roles']; initial: Rules; saved: () => Promise<void> }) {
  const [rules, setRules] = useState(initial)
  const [busy, setBusy] = useState(false)
  const manages = (actions: string[]) => actions.includes('system.admin') || actions.includes('app.manage')
  const roles = all.filter(r => !manages(r.actions))
  const admins = all.filter(r => manages(r.actions))
  const dirty = JSON.stringify(rules) !== JSON.stringify(initial)

  const limit = (id: string, on: boolean) => setRules(cur => {
    const { [id]: _, ...rest } = cur
    // 今使えている人がいきなり締め出されないよう、全員が使える状態から始める
    return on ? { ...rest, [id]: Object.fromEntries(roles.filter(r => r.actions.length > 0).map(r => [r.id, 'write' as const])) } : rest
  })
  const grant = (id: string, role: string, level: string) => setRules(cur => {
    const { [role]: _, ...rest } = cur[id]!
    return { ...cur, [id]: level ? { ...rest, [role]: level as Level } : rest }
  })
  const save = async () => {
    setBusy(true)
    try {
      await call('PUT', `/apps/${appId}/objects/${object.id}/access`, Object.entries(rules).map(([fieldId, grants]): AccessRule => ({ objectId: object.id, fieldId, grants })))
      toast('保存しました'); await saved()
    } catch (e) { toastError(e) } finally { setBusy(false) }
  }
  /** 必須なのに入力できないロールがあり、初期値もない項目。そのロールはレコードを作れなくなる。 */
  const blocks = (f: Field) => f.required && f.type !== 'boolean' && f.options.default === undefined && rules[f.id]
    ? roles.filter(r => r.actions.includes('record.write') && rules[f.id]![r.id] !== 'write' && (!rules[''] || rules[''][r.id] === 'write')) : []

  const row = (id: string, name: string, kind: string, field?: Field) => {
    const grants = rules[id]
    const computed = !!field && isComputed(field)
    const stuck = field ? blocks(field) : []
    return <tr key={id} className={id ? '' : 'whole'}><th scope="row">{name}<small className="muted">{kind}</small>
      {stuck.length > 0 && <small className="err">必須で初期値もないため、「{stuck.map(r => r.name).join('」「')}」だけの人はレコードを作成できません</small>}</th>
      <td><select aria-label={`${name}の制限`} value={grants ? 'on' : ''} onChange={e => limit(id, e.target.value === 'on')}><option value="">制限しない</option><option value="on">ロールで制限</option></select></td>
      {roles.map(r => <td key={r.id}>{!grants ? <span className="muted">—</span>
        : <select aria-label={`${name}: ${r.name}`} className={grants[r.id] ? '' : 'none'} value={computed && grants[r.id] ? 'read' : grants[r.id] ?? ''} onChange={e => grant(id, r.id, e.target.value)}>
          {!computed && <option value="write">編集</option>}<option value="read">閲覧</option><option value="">なし</option></select>}</td>)}</tr>
  }
  return (
    <div className="page access">
      <BackLink to={`/apps/${appId}/${object.id}/settings`} label="項目の設定に戻る" />
      <div className="row between"><h1>{object.label}の権限</h1><button className="primary" disabled={!dirty || busy} onClick={save}>保存</button></div>
      <ul className="muted notes">
        <li>「制限しない」のところは、アプリの権限がそのまま使われます。制限しても、アプリの権限より広がることはありません。</li>
        <li>複数のロールを持つ人には、いちばん強いものが使われます。項目の権限は、テーブル全体の権限を超えません。</li>
        <li>閲覧できない項目は、一覧・検索・履歴・通知のどこにも出ません。その項目を使う数式も見えなくなります。</li>
        <li>アプリを管理できるロール({admins.map(r => r.name).join('、')})は、制限されません。</li>
      </ul>
      <div className="wide"><table className="plain"><thead><tr><th>対象</th><th>制限</th>{roles.map(r => <th key={r.id}>{r.name}<small className="muted">アプリ: {strongest.find(([a]) => r.actions.includes(a))?.[1] ?? '権限なし'}</small></th>)}</tr></thead>
        <tbody>{row('', 'テーブル全体', 'すべての項目とレコード')}{object.fields.map(f => row(f.id, f.label, typeLabels[f.type], f))}</tbody></table></div>
      {roles.length === 0 && <p className="muted">制限できるロールがありません。「管理」画面でロールを追加してください。</p>}
    </div>
  )
}
