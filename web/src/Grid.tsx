import { useCallback, useEffect, useMemo, useState } from 'react'
import { ApiError, call, get, type AppInfo, type Branch, type FieldValues, type Mode, type Obj, type Rec, type RecPage, type Schema, type Values, type View } from './api'
import { BulkEdit } from './Branches'
import { CardView } from './CardView'
import { publish, Slot } from './extensions'
import { MatchContext } from './fields'
import { FilterChips, FilterPanel, usable, type LoadValues } from './Filters'
import { Icon, type IconName } from './icons'
import { useFilterRefs, type ListProps } from './list'
import { words } from './match'
import { ColumnsMenu, loadMine, MINE, SortMenu, ViewMenu } from './Menus'
import { PivotView } from './PivotView'
import { RecordPanel } from './RecordPanel'
import { TableView } from './TableView'
import { go, isDev, Popover, toastError, useSession } from './ui'
import { sameLook, tidy, type Look } from './view'
import { WbsView } from './WbsView'

interface Props {
  app: AppInfo; object: Obj; schema: Schema; recordId?: string; reloadSchema: () => Promise<void>
  branch?: Branch; onChanged?: () => void // データブランチを表示するとき
}

const modes: [Mode | undefined, string, IconName][] = [[undefined, '表', 'table'], ['card', 'カード', 'card'], ['wbs', 'WBS', 'wbs'], ['pivot', 'ピボット', 'pivot']]

/** 横断検索から「この一覧で見る」を選んだときの検索語。一覧が開いていなければ、開いたときに使う。 */
let asked: { objectId: string; text: string } | undefined
export const askSearch = (objectId: string, text: string) => { asked = { objectId, text }; dispatchEvent(new Event('leaf-search')) }

interface Kept { viewId: string; look: Partial<Look>; text: string; back?: Partial<Look> }

export function Grid({ app, object, schema, recordId, reloadSchema, branch, onChanged }: Props) {
  const { me } = useSession()
  const editable = !object.readOnly && (branch ? app.canDraft && branch.status === 'draft' : app.canWrite)
  const mineKey = `leaf.views.${me.id}.${app.id}.${object.id}`
  const keptKey = `leaf.list.${me.id}.${app.id}.${object.id}~${branch?.id ?? ''}`
  const [mine, setMineState] = useState(() => loadMine(mineKey))
  const setMine = (v: View[]) => { localStorage.setItem(mineKey, JSON.stringify(v)); setMineState(v) }

  const clean = useCallback((c?: Partial<View['config']>) => { const l = tidy(object, c); return { ...l, filters: l.filters.filter(f => usable(object, f)) } }, [object])
  const [kept] = useState<Kept | undefined>(() => { // ほかの画面に移って戻ったときに、作業中の表示を戻す
    try { return JSON.parse(sessionStorage.getItem(keptKey) ?? 'null') ?? undefined } catch { return undefined }
  })
  const [viewId, setViewId] = useState(kept?.viewId ?? '')
  const [raw, setLook] = useState<Partial<Look>>(kept?.look ?? {})
  const look = useMemo(() => clean(raw), [clean, raw])
  const [back, setBack] = useState<Partial<Look> | undefined>(kept?.back) // 明細から戻る先のピボット
  const [text, setText] = useState(kept?.text ?? '')
  const [search, setSearch] = useState(text)
  const [panel, setPanel] = useState(false)
  const [bulk, setBulk] = useState(false)
  const [menu, setMenu] = useState<{ id: 'view' | 'columns' | 'sort'; anchor: HTMLElement }>()
  const [revision, setRevision] = useState(0)
  const [info, setInfo] = useState<{ total?: number; refs: Record<string, string> }>({ refs: {} })
  useEffect(() => { const t = setTimeout(() => setSearch(text.trim()), 300); return () => clearTimeout(t) }, [text])
  useEffect(() => { void publish('list.show', { appId: app.id, object }) }, [app.id, object])
  useEffect(() => { sessionStorage.setItem(keptKey, JSON.stringify({ viewId, look: raw, text, back } satisfies Kept)) }, [keptKey, viewId, raw, text, back])

  const source = viewId.startsWith(MINE) ? mine.find(v => v.id === viewId) : object.views.find(v => v.id === viewId)
  const dirty = !sameLook(look, clean(source?.config))
  const patch = useCallback((c: Partial<Look>) => setLook(l => ({ ...l, ...c })), [])
  const choose = (id: string, config?: View['config']) => {
    const v = [...mine, ...object.views].find(x => x.id === id)
    setViewId(id); setLook((config ?? v?.config ?? {}) as Partial<Look>); setBack(undefined)
  }
  useEffect(() => {
    const take = () => {
      if (asked?.objectId !== object.id) return
      const t = asked.text
      asked = undefined
      setViewId(''); setLook({}); setBack(undefined); setText(t); setSearch(t)
    }
    take()
    addEventListener('leaf-search', take)
    return () => removeEventListener('leaf-search', take)
  }, [object.id])

  const branchId = branch?.id
  const filterText = JSON.stringify(look.filters), sortText = JSON.stringify(look.sort)
  const url = useCallback<ListProps['url']>((path, extra, filters) => `/apps/${app.id}/objects/${object.id}/${path}?` + new URLSearchParams({
    q: search, filter: filters ? JSON.stringify(filters) : filterText, ...(path === 'records' && { sort: sortText }), ...extra, ...(branchId && { branch: branchId }),
  }), [app.id, object.id, search, filterText, sortText, branchId])
  const loaded = useCallback((total: number, refs: Record<string, string>) => setInfo(i => ({ total, refs: { ...i.refs, ...refs } })), [])
  const changed = () => { setRevision(n => n + 1); onChanged?.() }
  const open = (id?: string) => go(`/apps/${app.id}/${object.id}${branch && id !== 'settings' ? '~' + branch.id : ''}${id ? '/' + id : ''}`)
  const loadValues: LoadValues = (field, contains) => get<FieldValues>(url(`values/${field.id}`, { contains }, look.filters.filter(f => !(f.field === field.id && f.op === 'in'))))
  const refs = useFilterRefs(app.id, object, look.filters, info.refs)

  const save = async (rec: Rec, values: Values): Promise<RecPage | 'stale' | undefined> => {
    try {
      const { errors } = await publish('record.beforeSave', { appId: app.id, object, record: rec, values, errors: {} })
      if (Object.keys(errors).length) throw new ApiError('invalid', '', errors)
      const page = await call<RecPage>('PATCH', `/apps/${app.id}/objects/${object.id}/records/${rec.id}${branch ? '?branch=' + branch.id : ''}`, { version: rec.version, values })
      void publish('record.afterSave', { appId: app.id, object, recordId: rec.id })
      onChanged?.()
      return page
    } catch (e) {
      toastError(e)
      if (e instanceof ApiError && e.code === 'conflict') { setRevision(n => n + 1); return 'stale' }
      return undefined
    }
  }

  const props: ListProps = { app, object, schema, branch, look, patch, search, editable, recordId, open, save, revision, url, loaded }
  const toggleMenu = (id: 'view' | 'columns' | 'sort') => (e: { currentTarget: HTMLElement }) => setMenu(menu?.id === id ? undefined : { id, anchor: e.currentTarget })
  const terms = useMemo(() => words(search), [search])
  const none = object.fields.length === 0
  const empty = none ? <>項目がまだありません。{app.canManage && <a href={`#/apps/${app.id}/${object.id}/settings`}>項目の設定</a>}{app.canManage && 'から追加してください。'}</> : look.filters.length || search ? '条件に合うレコードがありません' : 'レコードはまだありません'
  const pivot = look.mode === 'pivot'

  return (
    <div className="listing">
      <div className="toolbar">
        <h1>{object.label}</h1>
        <button className="view-button" aria-haspopup="dialog" aria-expanded={menu?.id === 'view'} aria-label={`ビュー: ${source?.name ?? '標準'}${dirty ? '(変更あり)' : ''}`} onClick={toggleMenu('view')}><Icon name="view" />{source?.name ?? '標準'}{dirty && <span className="dot" title="保存していない変更があります" />}<Icon name="chevron" /></button>
        <div className="segment" role="group" aria-label="表示方法">{modes.map(([m, label, icon]) => <button key={label} aria-pressed={look.mode === m} title={label} onClick={() => { patch({ mode: m }); setBack(undefined) }}><Icon name={icon} /><span>{label}</span></button>)}</div>
        <span className="grow" />
        <Slot name="list.actions" ctx={{ appId: app.id, object }} />
        {!branch && !isDev(app.id) && <button onClick={() => open('branches')}>ブランチ</button>}
        {!branch && app.canManage && <button onClick={() => open('settings')}>項目の設定</button>}
        {branch && editable && !none && <button disabled={!info.total} onClick={() => setBulk(true)}>一括編集</button>}
        {editable && !none && <button className="primary" onClick={() => open('new')}>+ 新規</button>}
      </div>
      <div className="toolbar">
        <span className="search"><Icon name="search" /><input type="search" placeholder="この一覧を検索" aria-label="検索" value={text} onChange={e => setText(e.target.value)} /></span>
        <button aria-pressed={panel} onClick={() => setPanel(!panel)}><Icon name="filter" />絞り込み{look.filters.length > 0 && <b className="badge">{look.filters.length}</b>}</button>
        {!pivot && <button aria-haspopup="dialog" aria-expanded={menu?.id === 'sort'} onClick={toggleMenu('sort')}><Icon name="up" />並べ替え{look.sort.length > 0 && <b className="badge">{look.sort.length}</b>}</button>}
        {!pivot && <button disabled={none} aria-haspopup="dialog" aria-expanded={menu?.id === 'columns'} onClick={toggleMenu('columns')}><Icon name="columns" />表示項目</button>}
        <FilterChips object={object} filters={look.filters} search={search} refs={refs} onChange={filters => patch({ filters })} clearSearch={() => { setText(''); setSearch('') }} edit={() => setPanel(true)} />
      </div>
      {back && <div className="active-filters"><button onClick={() => { setLook(back); setBack(undefined) }}><Icon name="left" />ピボットに戻る</button><span className="muted">集計のもとになったレコードを表示しています</span></div>}
      {panel && <FilterPanel appId={app.id} object={object} refs={refs} value={look.filters} load={loadValues} onChange={filters => patch({ filters })} onClose={() => setPanel(false)} />}
      <MatchContext value={terms}><div className="surface">
        {look.mode === 'card' ? <CardView {...props} empty={empty} />
          : look.mode === 'wbs' ? <WbsView {...props} empty={empty} />
          : pivot ? <PivotView {...props} drill={filters => { setBack(raw); patch({ mode: undefined, filters: [...look.filters, ...filters] }) }} />
          : <TableView {...props} load={loadValues} refs={refs} onEmpty={empty} />}
      </div></MatchContext>
      {menu && <Popover key={menu.id} anchor={menu.anchor} className={menu.id + '-menu'} label={{ view: 'ビュー', columns: '表示項目', sort: '並べ替え' }[menu.id]} onClose={() => setMenu(undefined)}>
        {menu.id === 'view' ? <ViewMenu {...{ app, object, viewId: source ? viewId : '', mine, setMine, look, dirty, choose, reloadSchema }} reset={() => choose(source ? viewId : '')} close={() => { setMenu(undefined); menu.anchor.focus() }} />
          : menu.id === 'columns' ? <ColumnsMenu object={object} look={look} patch={patch} /> : <SortMenu object={object} look={look} patch={patch} />}
      </Popover>}
      {bulk && branch && info.total !== undefined && <BulkEdit url={`/apps/${app.id}/objects/${object.id}/branches/${branch.id}/bulk`} appId={app.id} object={object}
        filters={look.filters} search={search} total={info.total} onClose={() => setBulk(false)} done={changed} />}
      {recordId && <RecordPanel key={recordId} app={app} object={object} schema={schema} recordId={recordId === 'new' ? undefined : recordId}
        branch={branch} editable={editable} onClose={() => open()} onSaved={changed} />}
    </div>
  )
}
