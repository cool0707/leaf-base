import { useId, useState } from 'react'
import { call, get, type DirectoryCatalog, type DirectoryCondition, type DirectoryRule, type DirectorySettings, type DirectoryTest, type DepartmentSource, type Role } from './api'
import { Form, Labeled, Pending, toast, useLoad, useSession } from './ui'

/** 選択肢に最初から出す属性。これ以外も、名前を入力すれば使える。 */
const attributeLabels: Record<string, string> = {
  department: '部署', title: '役職', company: '会社', division: '事業部', departmentNumber: '部署番号', employeeType: '雇用区分', employeeID: '従業員ID', employeeNumber: '従業員番号', description: '説明',
  displayName: '表示名', cn: '氏名(cn)', sn: '姓', givenName: '名', sAMAccountName: 'ログオン名', userPrincipalName: 'ユーザープリンシパル名(UPN)', mail: 'メールアドレス',
}
const opLabels = { equals: 'と同じ', prefix: 'で始まる', contains: 'を含む' }
const ruleAttributes = ['department', 'title', 'company', 'division', 'departmentNumber', 'employeeType', 'employeeID', 'employeeNumber', 'description']
const attributeText = (name: string) => (attributeLabels[name] ? `${attributeLabels[name]}(${name})` : name)

function AttributeSelect({ label, value, names, none, catalog, onChange }: { label: string; value: string; names: string[]; none?: string; catalog?: DirectoryCatalog; onChange: (v: string) => void }) {
  const [other, setOther] = useState(!names.includes(value) && !(none && !value))
  const list = useId()
  return <>
    <select aria-label={label} value={other ? 'other:' : value} onChange={e => { const o = e.target.value === 'other:'; setOther(o); onChange(o ? '' : e.target.value) }}>
      {none && <option value="">{none}</option>}{names.map(n => <option key={n} value={n}>{attributeText(n)}</option>)}<option value="other:">その他の属性…</option></select>
    {other && <><input aria-label={label + 'の名前'} placeholder="例: extensionAttribute1" required list={list} value={value} onChange={e => onChange(e.target.value.trim())} />
      <datalist id={list}>{catalog?.attributes.map(a => <option key={a} value={a}>{attributeLabels[a]}</option>)}</datalist></>}
  </>
}

function Condition({ c, catalog, onChange, onRemove }: { c: DirectoryCondition; catalog?: DirectoryCatalog; onChange: (c: DirectoryCondition) => void; onRemove?: () => void }) {
  const list = useId()
  const values = c.kind === 'attribute' ? catalog?.values[c.attribute.toLowerCase()] : undefined
  return (
    <div className="row condition">
      <select aria-label="条件の種類" value={c.kind} onChange={e => onChange(e.target.value === 'group' ? { kind: 'group', sid: '', name: '' } : { kind: 'attribute', attribute: 'department', op: 'equals', value: '' })}>
        <option value="group">グループ</option><option value="attribute">属性</option></select>
      {c.kind === 'group' ? <>
        <input aria-label="グループ" required list={list} value={c.name} readOnly={!catalog} placeholder={catalog ? '名前の一部を入力して選ぶ' : '先に候補を読み込んでください'}
          ref={el => el?.setCustomValidity(c.sid ? '' : catalog ? '候補からグループを選んでください' : '先にADから候補を読み込んでください')}
          onChange={e => { const name = e.target.value, g = catalog?.groups.find(g => g.name.toLowerCase() === name.toLowerCase()); onChange({ kind: 'group', name: g?.name ?? name, sid: g?.sid ?? '' }) }} />
        <datalist id={list}>{catalog?.groups.map(g => <option key={g.sid} value={g.name}>{g.description}</option>)}</datalist><span>に入っている</span>
      </> : <>
        <AttributeSelect label="属性" value={c.attribute} names={ruleAttributes} catalog={catalog} onChange={attribute => onChange({ ...c, attribute })} />
        <span>が</span>
        <input aria-label="値" required list={list} value={c.value} placeholder={values ? '選ぶか入力する' : '値'} onChange={e => onChange({ ...c, value: e.target.value })} />
        <datalist id={list}>{values?.map(v => <option key={v.value} value={v.value}>{v.count}人</option>)}</datalist>
        <select aria-label="比べ方" value={c.op} onChange={e => onChange({ ...c, op: e.target.value as typeof c.op })}>{Object.entries(opLabels).map(([k, l]) => <option key={k} value={k}>{l}</option>)}</select>
      </>}
      {onRemove && <button type="button" className="icon" aria-label="条件を削除" onClick={onRemove}>✕</button>}
    </div>
  )
}

export function Directory() {
  const { data, error } = useLoad(async () => {
    const [settings, roles] = await Promise.all([get<DirectorySettings>('/admin/directory'), get<Role[]>('/admin/roles')])
    return { settings, roles }
  }, [])
  return data ? <Editor initial={data.settings} roles={data.roles} /> : <Pending error={error} />
}

let lastKey = 0
const newKey = () => ++lastKey
const withKeys = (rules: DirectoryRule[]) => rules.map(r => ({ ...r, key: newKey(), conditions: r.conditions.map(c => ({ c, key: newKey() })) }))

const orgAttributes = ['department', 'company', 'division', 'departmentNumber', 'description']
const separators: Record<string, string> = { '/': '/(スラッシュ)', ' ': '空白', '・': '・(中点)', '-': '-(ハイフン)', '_': '_(下線)', '>': '>', ',': ',(カンマ)' }

function DepartmentSourceEditor({ v, catalog, onChange }: { v: DepartmentSource; catalog?: DirectoryCatalog; onChange: (v: DepartmentSource) => void }) {
  const { org } = useSession()
  const sample = v.mode === 'split' && v.attribute ? catalog?.values[v.attribute.toLowerCase()]?.slice(0, 3).map(x => x.value).join('、') : ''
  return <>
    <div className="row condition"><span className="name">部署</span><select aria-label="部署の決め方" value={v.mode} onChange={e => {
      const mode = e.target.value as DepartmentSource['mode']
      onChange(mode === 'split' ? { mode, attribute: 'department', separator: '/' } : mode === 'levels' ? { mode, levels: {} } : { mode })
    }}><option value="">使わない</option><option value="levels">段階ごとに属性を選ぶ</option><option value="split">1つの属性を区切って使う</option></select></div>
    {v.mode === 'levels' && org.levels.map(l => <div className="row condition nested" key={l.id}><span className="name">{l.name}</span>
      <AttributeSelect label={l.name + 'にする属性'} none="なし" value={v.levels?.[l.id] ?? ''} names={orgAttributes} catalog={catalog} onChange={a => onChange({ ...v, levels: { ...v.levels, [l.id]: a } })} /></div>)}
    {v.mode === 'split' && <><div className="row condition nested"><AttributeSelect label="部署にする属性" value={v.attribute ?? ''} names={orgAttributes} catalog={catalog} onChange={attribute => onChange({ ...v, attribute })} /><span>を</span>
      <select aria-label="区切り文字" value={v.separator} onChange={e => onChange({ ...v, separator: e.target.value })}>{Object.entries(separators).map(([k, l]) => <option key={k} value={k}>{l}</option>)}</select><span>で区切る</span></div>
      <p className="muted nested">左から順に {org.levels.map(l => l.name).join('、')} とします。{sample && `今の値の例: ${sample}`}</p></>}
    {v.mode !== '' && <p className="muted nested">leaf-baseにない部署は、ログインしたときに自動で追加します。</p>}
  </>
}

function Editor({ initial, roles }: { initial: DirectorySettings; roles: Role[] }) {
  const { org } = useSession()
  const [profile, setProfile] = useState({ displayName: initial.displayName, email: initial.email, title: initial.title, department: initial.department, sync: initial.sync })
  const [rules, setRules] = useState(() => withKeys(initial.rules))
  const [cred, setCred] = useState({ username: '', password: '' }) // この画面を閉じるまでだけ持つ
  const [catalog, setCatalog] = useState<DirectoryCatalog>()
  const [target, setTarget] = useState('')
  const [result, setResult] = useState<DirectoryTest>()
  const levels = Object.fromEntries(org.levels.flatMap(l => { const a = profile.department.levels?.[l.id]; return a ? [[l.id, a]] : [] })) // 削除された段階は送らない
  const settings = (): DirectorySettings => ({ ...profile, department: profile.department.mode === 'levels' ? { mode: 'levels', levels } : profile.department, rules: rules.map(r => ({ roleId: r.roleId, conditions: r.conditions.map(x => x.c) })) })
  const patch = (key: number, fn: (r: (typeof rules)[number]) => (typeof rules)[number]) => { setResult(undefined); setRules(rules.map(r => (r.key === key ? fn(r) : r))) }
  const blank = (): DirectoryCondition => ({ kind: 'attribute', attribute: 'department', op: 'equals', value: '' })
  const isAdmin = (id: string) => roles.find(r => r.id === id)?.permissions.some(p => p.action === 'system.admin')
  return (
    <main className="page directory">
      <div className="row between"><h1>Active Directoryとの対応</h1><a href="#/admin">管理に戻る</a></div>

      <section className="sheet"><h2>候補の読み込み</h2>
        <p className="muted">グループや部署などを一覧から選べるよう、あなたのWindowsアカウントでADを読みます。パスワードは保存しません。</p>
        <Form submit="ADから読み込む" onSubmit={async () => { setCatalog(await call<DirectoryCatalog>('POST', '/admin/directory/browse', cred)) }}>
          <div className="row"><Labeled label="Windowsのユーザー名"><input autoComplete="username" autoCapitalize="none" spellCheck={false} required value={cred.username} onChange={e => setCred({ ...cred, username: e.target.value })} /></Labeled>
            <Labeled label="Windowsのパスワード"><input type="password" autoComplete="current-password" required value={cred.password} onChange={e => setCred({ ...cred, password: e.target.value })} /></Labeled></div>
        </Form>
        {catalog && <p role="status">グループ{catalog.groups.length}件と、ユーザー{catalog.users}人が使っている値を読み込みました。{catalog.truncated && '件数が多いため、一部だけです。'}</p>}
      </section>

      <Form submit="保存" onSubmit={async () => { await call('PUT', '/admin/directory', settings()); toast('保存しました。各ユーザーには、次にADでログインしたときに反映します') }}>
        <section className="sheet"><h2>ユーザー情報</h2>
          <div className="row condition"><span className="name">表示名</span><AttributeSelect label="表示名にする属性" value={profile.displayName} names={['displayName', 'cn', 'sn', 'givenName', 'sAMAccountName']} catalog={catalog} onChange={displayName => setProfile({ ...profile, displayName })} /></div>
          <div className="row condition"><span className="name">メールアドレス</span><AttributeSelect label="メールアドレスにする属性" value={profile.email} names={['mail', 'userPrincipalName']} catalog={catalog} onChange={email => setProfile({ ...profile, email })} /></div>
          <div className="row condition"><span className="name">役職</span><AttributeSelect label="役職にする属性" none="使わない" value={profile.title} names={['title', 'employeeType', 'description']} catalog={catalog} onChange={title => setProfile({ ...profile, title })} /></div>
          <DepartmentSourceEditor v={profile.department} catalog={catalog} onChange={department => { setResult(undefined); setProfile({ ...profile, department }) }} />
          <label className="check"><input type="checkbox" checked={profile.sync} onChange={e => setProfile({ ...profile, sync: e.target.checked })} />ADでログインするたびに更新する(外すと最初の登録のときだけ使い、すでにいるユーザーには反映しません)</label>
        </section>

        <section className="sheet"><h2>ロールの自動割り当て</h2>
          <p className="muted">ADでログインするたびに判定し、当てはまらなくなったロールは外します。管理者が手で付けたロールは変わりません。</p>
          {rules.map((r, i) => <fieldset key={r.key} aria-label={`割り当て${i + 1}`}>
            {r.conditions.map(({ c, key }, j) => <div key={key} className="and">{j > 0 && <span className="muted">かつ</span>}
              <Condition c={c} catalog={catalog} onChange={n => patch(r.key, x => ({ ...x, conditions: x.conditions.map(y => (y.key === key ? { ...y, c: n } : y)) }))}
                onRemove={r.conditions.length > 1 ? () => patch(r.key, x => ({ ...x, conditions: x.conditions.filter(y => y.key !== key) })) : undefined} /></div>)}
            <button type="button" className="link" onClick={() => patch(r.key, x => ({ ...x, conditions: [...x.conditions, { key: newKey(), c: blank() }] }))}>+ 条件を追加(すべてに当てはまる人だけにする)</button>
            <div className="row grant"><span>→ ロール</span><select aria-label="付けるロール" required value={r.roleId} onChange={e => patch(r.key, x => ({ ...x, roleId: e.target.value }))}><option value="">選んでください</option>{roles.map(x => <option key={x.id} value={x.id}>{x.name}</option>)}</select><span>を付ける</span>
              <button type="button" className="end" onClick={() => { setResult(undefined); setRules(rules.filter(x => x.key !== r.key)) }}>この割り当てを削除</button></div>
            {isAdmin(r.roleId) && <p className="notice change">当てはまる人は全員、すべてを操作できるシステム管理者になります。</p>}
          </fieldset>)}
          <button type="button" onClick={() => setRules([...rules, { key: newKey(), roleId: '', conditions: [{ key: newKey(), c: blank() }] }])}>+ 割り当てを追加</button>
        </section>
      </Form>

      <section className="sheet"><h2>保存する前に試す</h2>
        <p className="muted">上の画面の内容で、ある人がログインするとどうなるかを調べます。何も変更しません。</p>
        {!catalog ? <p>先に、ADから候補を読み込んでください。</p> : <Form submit="調べる" onSubmit={async () => { setResult(undefined); setResult(await call<DirectoryTest>('POST', '/admin/directory/test', { ...cred, target, settings: settings() })) }}>
          <Labeled label="調べる人のWindowsのユーザー名"><input autoCapitalize="none" spellCheck={false} required value={target} onChange={e => { setTarget(e.target.value); setResult(undefined) }} /></Labeled></Form>}
        {result && <table className="plain" aria-label="調べた結果"><tbody>
          <tr><th>付くロール</th><td>{result.roleIds.map(id => roles.find(r => r.id === id)?.name).join('、') || 'なし'}</td></tr>
          <tr><th>表示名</th><td>{result.displayName}</td></tr><tr><th>メールアドレス</th><td>{result.email}</td></tr>
          {profile.department.mode !== '' && <tr><th>部署</th><td>{result.department.map(p => `${p.name}(${org.levels.find(l => l.id === p.levelId)?.name})`).join(' / ') || 'なし'}</td></tr>}
          {profile.title && <tr><th>役職</th><td>{result.title || 'なし'}</td></tr>}
          {Object.entries(result.attributes).map(([k, v]) => <tr key={k}><th>{attributeText(k)}</th><td>{v.join('、') || <span className="muted">値なし</span>}</td></tr>)}</tbody></table>}
      </section>
    </main>
  )
}
