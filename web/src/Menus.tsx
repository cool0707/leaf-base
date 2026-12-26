// 一覧の上に並ぶ、ビュー・並べ替え・表示項目のメニュー。
import { useState } from 'react'
import { call, type AppInfo, type Field, type Obj, type View } from './api'
import { asValue, isSortable } from './fields'
import { Icon } from './icons'
import { Form, toast, toastError } from './ui'
import { moveColumn, shownFields, tidy, type Look } from './view'

/** 自分だけのビューは、このブラウザーに保存する。 */
export function loadMine(key: string): View[] {
  try {
    const list = JSON.parse(localStorage.getItem(key) ?? '[]') as View[]
    return Array.isArray(list) ? list.filter(v => v && v.id && v.name && v.config) : []
  } catch (e) { console.warn('保存したビューを読めませんでした', e); return [] }
}

/** 選んでいるビュー。空なら標準。自分のビューは先頭に mine: を付ける。 */
export const MINE = 'mine:'

export function ViewMenu({ app, object, viewId, mine, setMine, look, dirty, choose, reset, reloadSchema, close }: {
  app: AppInfo; object: Obj; viewId: string; mine: View[]; setMine: (v: View[]) => void; look: Look; dirty: boolean
  choose: (id: string, config?: View['config']) => void; reset: () => void; reloadSchema: () => Promise<void>; close: () => void
}) {
  const [naming, setNaming] = useState<View>() // 名前を変えるビュー。id が空なら新規
  const [name, setName] = useState('')
  const [shared, setShared] = useState(false)
  const base = `/apps/${app.id}/objects/${object.id}/views`
  const own = (id: string) => id.startsWith(MINE)
  const put = async (v: View) => {
    if (own(v.id)) setMine(mine.map(x => (x.id === v.id ? v : x)))
    else { await call('PUT', `${base}/${v.id}`, { name: v.name, config: v.config }); await reloadSchema() }
  }
  const overwrite = (v: View) => {
    if (!own(v.id) && !confirm(`共有ビュー「${v.name}」を今の表示で上書きしますか？\nこのビューを使う全員の表示が変わります。`)) return
    put({ ...v, config: look }).then(() => { choose(v.id, look); toast('ビューを上書きしました'); close() }, toastError)
  }
  const remove = async (v: View) => {
    if (!confirm(`ビュー「${v.name}」を削除しますか？${own(v.id) ? '' : '\n全員の一覧から消えます。'}`)) return
    try {
      if (own(v.id)) setMine(mine.filter(x => x.id !== v.id))
      else { await call('DELETE', `${base}/${v.id}`); await reloadSchema() }
      if (viewId === v.id) choose('', look)
    } catch (e) { toastError(e) }
  }
  const row = (v: View, editable: boolean) => <div className={'view-row' + (v.id === viewId ? ' on' : '')} key={v.id}>
    <button className="name" aria-pressed={v.id === viewId} onClick={() => { choose(v.id); close() }}><Icon name="check" />{v.name}</button>
    {editable && <span className="tools">
      <button className="link" onClick={() => overwrite(v)} title="今の表示で上書き" aria-label={`${v.name}を今の表示で上書き`}><Icon name="save" /></button>
      <button className="link" onClick={() => { setNaming(v); setName(v.name) }} aria-label={`${v.name}の名前を変更`}>名前</button>
      <button className="link danger" onClick={() => void remove(v)} aria-label={`${v.name}を削除`}>削除</button></span>}
  </div>
  const save = async () => {
    if (naming!.id) await put({ ...naming!, name: name.trim() })
    else if (shared) {
      const { id } = await call<{ id: string }>('POST', base, { name, config: look })
      await reloadSchema(); choose(id, look)
    } else {
      const v = { id: MINE + Date.now().toString(36), name: name.trim(), config: look }
      setMine([...mine, v]); choose(v.id, look)
    }
    toast(naming!.id ? '名前を変更しました' : 'ビューを保存しました'); close()
  }
  if (naming) return <Form submit="保存" onSubmit={save} extra={<button type="button" onClick={() => setNaming(undefined)}>戻る</button>}>
    <label className="field"><span>ビュー名</span><input required autoFocus maxLength={100} value={name} onChange={e => setName(e.target.value)} /></label>
    {!naming.id && app.canManage && <label className="check"><input type="checkbox" checked={shared} onChange={e => setShared(e.target.checked)} />このアプリを使う全員と共有する</label>}
    {!naming.id && !shared && <small className="muted">このブラウザーに、自分用として保存します</small>}
  </Form>
  return <>
    {row({ id: '', name: '標準', config: tidy(object) }, false)}
    {object.views.length > 0 && <><strong className="title">共有ビュー</strong>{object.views.map(v => row(v, app.canManage))}</>}
    {mine.length > 0 && <><strong className="title">自分のビュー</strong>{mine.map(v => row(v, true))}</>}
    <div className="items foot">
      {dirty && <button onClick={() => { reset(); close() }}>変更を元に戻す</button>}
      <button onClick={() => { setNaming({ id: '', name: '', config: look }); setName('') }}>今の表示を新しいビューとして保存</button></div>
  </>
}

export function ColumnsMenu({ object, look, patch }: { object: Obj; look: Look; patch: (c: Partial<Look>) => void }) {
  const [text, setText] = useState('')
  const shown = shownFields(object, look)
  const list = [...shown, ...object.fields.filter(f => !shown.includes(f))].filter(f => f.label.toLowerCase().includes(text.trim().toLowerCase()))
  const toggle = (f: Field, on: boolean) => {
    if (!on) return patch({ columns: shown.filter(x => x !== f).map(x => x.id), pinned: look.pinned.filter(x => x !== f.id) })
    // 元の並びで直前にある項目のうしろに戻す
    const ids = shown.map(x => x.id), before = object.fields.slice(0, object.fields.indexOf(f)).map(x => x.id).filter(x => ids.includes(x)).at(-1)
    ids.splice(before ? ids.indexOf(before) + 1 : 0, 0, f.id)
    patch({ columns: ids })
  }
  return <>
    <input type="search" placeholder="項目名で絞り込み" aria-label="項目名で絞り込み" value={text} onChange={e => setText(e.target.value)} />
    <div className="list">{list.map(f => {
      const i = shown.indexOf(f), on = i >= 0, pinned = look.pinned.includes(f.id)
      const near = (d: number) => { const x = shown[i + d]; return x && look.pinned.includes(x.id) === pinned ? x : undefined }
      return <div className="column-row" key={f.id}><label className="check"><input type="checkbox" checked={on} disabled={on && shown.length === 1} onChange={e => toggle(f, e.target.checked)} />{f.label}</label>
        {on && <span className="tools">
          <button className="icon" aria-pressed={pinned} aria-label={`${f.label}を左端に固定`} title="左端に固定" onClick={() => patch({ pinned: pinned ? look.pinned.filter(x => x !== f.id) : [...look.pinned, f.id] })}><Icon name="pin" /></button>
          <button className="icon" disabled={!near(-1)} aria-label={`${f.label}を前へ`} onClick={() => patch(moveColumn(object, look, f.id, near(-1)!.id, false))}><Icon name="up" /></button>
          <button className="icon" disabled={!near(1)} aria-label={`${f.label}を後ろへ`} onClick={() => patch(moveColumn(object, look, f.id, near(1)!.id, true))}><Icon name="down" /></button></span>}</div>
    })}{list.length === 0 && <small className="muted">該当なし</small>}</div>
    <div className="row foot"><button disabled={shown.length === object.fields.length} onClick={() => patch({ columns: shown.concat(object.fields.filter(f => !shown.includes(f))).map(f => f.id) })}>すべて表示</button>
      <button onClick={() => patch({ columns: [], pinned: [], widths: {} })}>初期状態に戻す</button></div>
  </>
}

export function SortMenu({ object, look, patch }: { object: Obj; look: Look; patch: (c: Partial<Look>) => void }) {
  const choices = [...object.fields.filter(f => isSortable(asValue(f).type)).map(f => ({ id: f.id, label: f.label })), { id: 'createdAt', label: '作成日時' }, { id: 'updatedAt', label: '更新日時' }]
  const rest = choices.filter(c => !look.sort.some(s => s.field === c.id))
  const set = (sort: Look['sort']) => patch({ sort })
  return <>
    {look.sort.length === 0 && <p className="muted">並べ替えの指定はありません。新しく作成したものから順に並びます。</p>}
    {look.sort.map((s, i) => <div className="row sort-row" key={s.field}><small className="muted">{i + 1}</small>
      <select aria-label={`${i + 1}番目の項目`} value={s.field} onChange={e => set(look.sort.map((x, j) => (j === i ? { ...x, field: e.target.value } : x)))}>{choices.filter(c => c.id === s.field || rest.includes(c)).map(c => <option key={c.id} value={c.id}>{c.label}</option>)}</select>
      <select aria-label={`${i + 1}番目の向き`} value={s.desc ? 'desc' : ''} onChange={e => set(look.sort.map((x, j) => (j === i ? { field: x.field, ...(e.target.value && { desc: true }) } : x)))}><option value="">昇順</option><option value="desc">降順</option></select>
      <button className="icon" disabled={i === 0} aria-label="優先順位を上げる" onClick={() => set(look.sort.map((x, j) => (j === i - 1 ? s : j === i ? look.sort[i - 1]! : x)))}><Icon name="up" /></button>
      <button className="icon" aria-label="この並べ替えを削除" onClick={() => set(look.sort.filter(x => x !== s))}><Icon name="close" /></button></div>)}
    <div className="row foot"><button disabled={!rest.length} onClick={() => set([...look.sort, { field: rest[0]!.id }])}>+ 並べ替えを追加</button>{look.sort.length > 0 && <button onClick={() => set([])}>すべて解除</button>}</div>
  </>
}
