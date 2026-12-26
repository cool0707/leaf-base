import { useEffect, useMemo, useState, type DragEvent } from 'react'
import { get, type Field, type Filter, type PeriodUnit, type PivotAxis, type PivotConfig, type PivotResult, type PivotValue } from './api'
import { asValue, formatValue, grouped, isNumeric, typeLabels, useValueText } from './fields'
import { Icon } from './icons'
import { copyText, type ListProps } from './list'
import { axisFilters, canShare, fnLabels, fnsFor, layout, narrow, periodLabel, stepEnd, unitLabels, type Head } from './pivot'
import { Pending, toast, toastError, useLoad } from './ui'

type Zone = 'rows' | 'columns' | 'values'
const zones: [Zone, string, number][] = [['rows', '行', 4], ['columns', '列', 4], ['values', '値', 8]]
const CELLS = 12000 // 一度に描く値の数の目安
const isTime = (f: Field) => f.type === 'date' || f.type === 'datetime'

/** 設定するまでは、最初の選択項目などで件数を数える。 */
function initial(fields: Field[]): PivotConfig {
  const first = fields.find(f => ['select', 'user', 'relation'].includes(f.type)) ?? fields.find(f => f.type === 'boolean' || f.type === 'date')
  return { rows: first ? [axisOf(first)] : [], columns: [], values: [{ fn: 'count' }] }
}
const axisOf = (f: Field): PivotAxis => ({ field: f.id, ...(isTime(f) && { unit: 'month' as const }) })
const valueOf = (f?: Field): PivotValue => (f ? { field: f.id, fn: fnsFor(f)[0]! } : { fn: 'count' })

export function PivotView(p: ListProps & { drill: (f: Filter[]) => void }) {
  const { object, look, patch, url, revision, loaded, schema } = p
  const fields = useMemo(() => object.fields.map(asValue), [object])
  const field = (id?: string) => fields.find(f => f.id === id)
  const config = useMemo<PivotConfig>(() => look.pivot ?? initial(fields), [look.pivot, fields])
  const values = config.values?.length ? config.values : [{ fn: 'count' as const }]
  const set = (c: Partial<PivotConfig>) => patch({ pivot: { ...config, ...c } })
  const request = JSON.stringify({ rows: config.rows, columns: config.columns, values })
  // 結果は、それを求めたときの設定と組にして扱う(設定を変えた直後に、古い結果と食い違わないように)
  const { data, error } = useLoad(async () => ({ result: await get<PivotResult>(url('pivot', { pivot: request })), asked: JSON.parse(request) as PivotConfig }), [url, request, revision, schema.version])
  useEffect(() => { if (data) loaded(data.result.total, data.result.refs) }, [data, loaded])
  const [closed, setClosed] = useState<Set<string>>(new Set())
  const [limit, setLimit] = useState(1)
  const [dragging, setDragging] = useState<{ zone: Zone; index: number }>()
  const [over, setOver] = useState<string>()
  const show = useValueText()

  const now = data && { ...data.asked, show: config.show, order: config.order, heat: config.heat }
  const table = useMemo(() => {
    if (!data || !now) return undefined
    const rank = new Map(fields.flatMap(f => (f.type === 'select' ? (f.options.choices ?? []).map((c, i) => [f.id + '/' + c.id, i] as const) : [])))
    return layout(data.result, now, closed, (side, axis, a, b) => {
      const x = now[side][axis]!, f = field(x.field)!
      if (x.unit || isTime(f)) return String(a) < String(b) ? -1 : 1
      if (isNumeric(f.type)) return Number(a) - Number(b)
      if (f.type === 'boolean') return Number(b) - Number(a)
      if (f.type === 'select') return (rank.get(f.id + '/' + String(a)) ?? 1e9) - (rank.get(f.id + '/' + String(b)) ?? 1e9)
      return show(f, a, data.result.refs).localeCompare(show(f, b, data.result.refs), 'ja', { numeric: true })
    })
  }, [data, config.show, config.order, config.heat, closed, fields]) // eslint-disable-line react-hooks/exhaustive-deps

  const heading = (side: 'rows' | 'columns', h: Head, level = h.depth - 1): string => {
    if (level < 0) return '総計'
    const v = h.path[level], x = now![side][level]!, f = field(x.field)!
    if (v === null || v === undefined) return '(空)'
    if (x.unit || f.type === 'datetime') return periodLabel(x.unit ?? 'day', String(v))
    if (x.step) return `${show({ ...f, options: { ...f.options, format: '' } }, v, {})} 〜 ${grouped(stepEnd(v, x.step, f.type === 'decimal' ? f.options.scale : 0))}未満`
    return f.type === 'multiselect' && Array.isArray(v) && !v.length ? '(空)' : show(f, v, data!.result.refs)
  }
  const valueName = (v: PivotValue) => (v.field ? `${field(v.field)?.label ?? ''}の${fnLabels[v.fn]}` : 'レコード数')
  const cellText = (r: Head, c: Head, i: number): string => {
    const share = table!.ratio(r, c, i)
    if (share !== undefined) return share === null ? '' : (share * 100).toFixed(1) + '%'
    const raw = table!.cell(r, c, i)
    if (raw === null) return ''
    const v = now!.values![i]!, f = field(v.field)
    if (!f || v.fn === 'count' || v.fn === 'distinct') return grouped(raw)
    if (v.fn === 'avg' && !f.options.format) return grouped(raw.includes('.') ? raw.replace(/\.?0+$/, '') : raw)
    return formatValue(f, raw)?.text ?? show(f, raw, {})
  }
  const drill = (r: Head, c: Head) => p.drill(narrow((['rows', 'columns'] as const).flatMap(side => (side === 'rows' ? r : c).path.flatMap((v, i) => { const x = now![side][i]!; return axisFilters(x, field(x.field)!, v) })),
    id => isNumeric(field(id)!.type)))
  const axisName = (x: PivotAxis) => { const f = field(x.field)!; return f.label + (isTime(f) && (x.unit ?? 'day') !== 'day' ? `(${unitLabels[x.unit!]})` : '') }
  const toggle = (side: 'rows' | 'columns', key: string) => setClosed(c => { const s = new Set(c); if (!s.delete(side + key)) s.add(side + key); return s })
  const closeAll = () => setClosed(new Set((['rows', 'columns'] as const).flatMap(side => data!.result[side].filter(x => x.length && x.length < now![side].length).map(x => side + JSON.stringify(x)))))

  const many = values.length > 1
  const copy = () => {
    if (!table || !now) return
    const safe = (s: string) => { const t = s.replace(/[\t\r\n]+/g, ' '); return /^[=+@]/.test(t) ? "'" + t : t } // 見出しが数式として扱われないようにする
    const depth = Math.max(1, now.rows.length)
    const path = (h: Head) => (h.depth ? h.path.map((_, i) => heading('columns', h, i)).join(' / ') + (h.total ? ' 計' : '') : '総計')
    const lines = [[...now.rows.map(axisName), ...(now.rows.length ? [] : ['']), ...table.columns.flatMap(c => now.values!.map(v => [now.columns.length ? path(c) : '', many || !now.columns.length ? valueName(v) : ''].filter(Boolean).join(' ')))].map(safe)]
    for (const r of table.rows) lines.push([
      ...Array.from({ length: depth }, (_, i) => safe(i < r.depth ? heading('rows', r, i) : i === r.depth ? (r.depth ? '計' : '総計') : '')),
      ...table.columns.flatMap(c => now.values!.map((v, i) => { const share = table.ratio(r, c, i); return share !== undefined ? cellText(r, c, i) : isTime(field(v.field) ?? fields[0]!) && v.field && (v.fn === 'min' || v.fn === 'max') ? cellText(r, c, i) : table.cell(r, c, i) ?? '' }))])
    copyText(lines.map(l => l.join('\t')).join('\n')).then(() => toast('コピーしました。Excelに貼り付けられます'), toastError)
  }

  // 行・列・値の設定
  const list = (z: Zone): (PivotAxis | PivotValue)[] => (z === 'values' ? values : config[z])
  const put = (z: Zone, items: (PivotAxis | PivotValue)[]) => set({ [z]: items })
  /** 行か列に加える指定。同じ項目を重ねて使えるのは、まとめ方の違う日付だけ。使えなければ undefined。 */
  const newAxis = (f: Field): PivotAxis | undefined => {
    const used = [...config.rows, ...config.columns].filter(x => x.field === f.id)
    if (!used.length) return axisOf(f)
    const unit = isTime(f) && (['month', 'year', 'quarter', 'fiscal', 'day', 'week'] as const).find(u => !used.some(x => (x.unit ?? 'day') === u))
    return unit ? { field: f.id, unit } : undefined
  }
  const add = (z: Zone, id: string) => {
    const f = field(id), item = z === 'values' ? valueOf(f) : newAxis(f!)
    if (item) put(z, [...list(z), item])
  }
  const move = (to: Zone, index: number) => {
    if (!dragging) return
    const item = list(dragging.zone)[dragging.index]!, f = field(item.field)
    setDragging(undefined); setOver(undefined)
    if (dragging.zone === to) {
      const items = list(to).filter((_, i) => i !== dragging.index)
      items.splice(index > dragging.index ? index - 1 : index, 0, item)
      return put(to, items)
    }
    if ((!f && to !== 'values') || list(to).length >= zones.find(z => z[0] === to)![2]) return
    const next = (dragging.zone === 'values') === (to === 'values') ? item : to === 'values' ? valueOf(f) : newAxis(f!)
    if (!next) return
    set({ [dragging.zone]: list(dragging.zone).filter((_, i) => i !== dragging.index), [to]: [...list(to).slice(0, index), next, ...list(to).slice(index)] })
  }
  const dropOn = (z: Zone, index: number) => ({
    onDragOver: (e: DragEvent) => { if (dragging) { e.preventDefault(); e.stopPropagation(); if (over !== z + index) setOver(z + index) } },
    onDrop: (e: DragEvent) => { e.preventDefault(); e.stopPropagation(); move(z, index) },
  })
  const chip = (z: Zone, item: PivotAxis | PivotValue, i: number) => {
    const f = field(item.field), change = (c: object) => put(z, list(z).map((x, j) => (j === i ? { ...x, ...c } : x)))
    const name = f?.label ?? 'レコード数'
    return <span key={i} className={'pivot-chip' + (over === z + i ? ' over' : '')} draggable onDragStart={e => { e.dataTransfer.effectAllowed = 'move'; e.dataTransfer.setData('text/plain', name); setDragging({ zone: z, index: i }) }} onDragEnd={() => { setDragging(undefined); setOver(undefined) }} {...dropOn(z, i)}>
      <b>{name}</b>
      {'fn' in item ? f && <select aria-label={`${name}の集計方法`} value={item.fn} onChange={e => change({ fn: e.target.value })}>{fnsFor(f).map(x => <option key={x} value={x}>{fnLabels[x]}</option>)}</select>
        : f && isTime(f) ? <select aria-label={`${name}のまとめ方`} value={item.unit ?? 'day'} onChange={e => change({ unit: e.target.value as PeriodUnit })}>{Object.entries(unitLabels).map(([v, label]) => <option key={v} value={v}>{label}</option>)}</select>
        : f && isNumeric(f.type) && <StepInput label={`${name}をまとめる幅`} value={item.step ?? ''} onChange={v => change({ step: v || undefined })} />}
      {i > 0 && <button className="icon" aria-label={`${name}を前へ`} onClick={() => put(z, list(z).map((x, j) => (j === i - 1 ? item : j === i ? list(z)[i - 1]! : x)))}><Icon name="left" /></button>}
      <button className="icon" aria-label={`${name}を${zones.find(x => x[0] === z)![1]}から外す`} disabled={z === 'values' && list(z).length === 1} onClick={() => put(z, list(z).filter((_, j) => j !== i))}><Icon name="close" /></button></span>
  }

  const perRow = table ? table.columns.length * (now!.values!.length) : 1
  const count = Math.max(50, Math.floor(CELLS / perRow)) * limit
  const lastRow = table?.rows.at(-1)
  const rows = !table ? [] : table.rows.length <= count ? table.rows : [...table.rows.slice(0, count), lastRow!]
  const nested = !!now && (now.rows.length > 1 || now.columns.length > 1)
  const shares = values.some(canShare)
  return <>
    <div className="pivot-setup">
      <div className="zones">{zones.map(([z, label, most]) => <div key={z} className={'zone' + (over === z + list(z).length ? ' over' : '')} role="group" aria-label={label} {...dropOn(z, list(z).length)}><strong>{label}</strong>
        {list(z).map((x, i) => chip(z, x, i))}
        <select aria-label={`${label}に追加`} className="add" value="" disabled={list(z).length >= most} onChange={e => add(z, e.target.value)}><option value="" disabled hidden>+ 追加</option>
          {z === 'values' && <option value="*">レコード数</option>}{fields.map(f => <option key={f.id} value={f.id} disabled={z !== 'values' && !newAxis(f)}>{f.label}({typeLabels[f.type]})</option>)}</select></div>)}</div>
      <div className="viewbar inner">
        <button disabled={!config.rows.length && !config.columns.length} onClick={() => set({ rows: config.columns, columns: config.rows })}>行と列を入れ替える</button>
        <label className="row"><span className="muted">値の見せ方</span><select value={config.show ?? ''} disabled={!shares} onChange={e => set({ show: (e.target.value || undefined) as PivotConfig['show'] })}><option value="">そのまま</option><option value="total">総計に対する割合</option><option value="row">行の合計に対する割合</option><option value="column">列の合計に対する割合</option></select></label>
        <label className="row"><span className="muted">行の並び</span><select value={config.order ?? ''} onChange={e => set({ order: (e.target.value || undefined) as PivotConfig['order'] })}><option value="">見出しの順</option><option value="desc">値の大きい順</option><option value="asc">値の小さい順</option></select></label>
        <label className="check"><input type="checkbox" checked={!!config.heat} onChange={e => set({ heat: e.target.checked || undefined })} />値の大きさで色分け</label>
        <span className="grow" />
        {nested && <><button onClick={() => setClosed(new Set())}>すべて開く</button><button onClick={closeAll}>すべて閉じる</button></>}
        <button disabled={!table || error !== undefined} onClick={copy}><Icon name="copy" />表をコピー</button>
      </div>
    </div>
    {error !== undefined && <Pending error={error} />}
    {error !== undefined ? null : !table || !now ? <Pending /> : data!.result.total === 0 ? <div className="empty">集計するレコードがありません</div> : <div className="scroll"><table className="pivot"
      onClick={e => { const td = (e.target as Element).closest<HTMLElement>('td[data-r]'); if (td) drill(rows[Number(td.dataset.r)]!, table.columns[Number(td.dataset.c)]!) }}
      onKeyDown={e => { const td = e.target as HTMLElement; if (td.dataset.r && (e.key === 'Enter' || e.key === ' ')) { e.preventDefault(); drill(rows[Number(td.dataset.r)]!, table.columns[Number(td.dataset.c)]!) } }}>
      <thead>
        {table.bands.map((band, i) => <tr key={i}>
          {i === 0 && <th className="corner" rowSpan={table.bands.length + (many ? 1 : 0)}><small>{now.columns.map(axisName).join(' › ')} →</small>{now.rows.map(axisName).join(' › ') || valueName(now.values![0]!)}</th>}
          {band.map((b, j) => <th key={j} scope="colgroup" colSpan={b.span * now.values!.length} rowSpan={b.rows} className={b.label === 'value' ? '' : 'sum'}>
            {b.label === 'value' && (b.head.branch || b.level < now.columns.length - 1) ? <button className="link" aria-expanded={b.head.open} onClick={() => toggle('columns', JSON.stringify(b.head.path.slice(0, b.level + 1)))}><Icon name={b.rows > 1 ? 'next' : 'chevron'} />{heading('columns', b.head, b.level)}</button>
              : b.label === 'value' ? heading('columns', b.head, b.level) : b.label === 'subtotal' ? '計' : '総計'}</th>)}</tr>)}
        {(many || !table.bands.length) && <tr>{!table.bands.length && <th className="corner">{now.rows.map(axisName).join(' › ')}</th>}
          {table.columns.flatMap((c, i) => now.values!.map((v, j) => <th key={i + '/' + j} className={'num' + (c.total && table.columns.length > 1 ? ' sum' : '')}>{valueName(v)}</th>))}</tr>}
      </thead>
      <tbody>{rows.map((r, i) => <tr key={r.key} className={!r.depth ? 'total' : r.branch ? 'sub' : ''}>
        <th scope="row" style={{ paddingLeft: 10 + Math.max(0, r.depth - 1) * 18 }}>{r.branch ? <button className="link" aria-expanded={r.open} onClick={() => toggle('rows', r.key)}><Icon name={r.open ? 'chevron' : 'next'} />{heading('rows', r)}</button> : <span className={now.rows.length > 1 && r.depth ? 'leaf' : ''}>{heading('rows', r)}</span>}</th>
        {table.columns.flatMap((c, j) => now.values!.map((_, k) => {
          const text = cellText(r, c, k), heat = table.heat(r, c, k)
          return <td key={j + '/' + k} {...(table.cell(r, c, k) !== null && { 'data-r': i, 'data-c': j, tabIndex: 0, title: 'もとのレコードを表示' })} className={c.total && table.columns.length > 1 ? 'sum' : ''}
            style={heat ? { background: `color-mix(in srgb, var(--${heat < 0 ? 'cold' : 'heat'}) ${Math.round(Math.abs(heat) * 70)}%, transparent)` } : undefined}>{text}</td>
        }))}</tr>)}</tbody>
    </table>
      {rows.length < table.rows.length && <div className="more"><small className="muted">{(table.rows.length - 1).toLocaleString()}行のうち{count.toLocaleString()}行を表示しています</small><button onClick={() => setLimit(limit + 1)}>さらに表示</button></div>}
    </div>}
    {data && error === undefined && <div className="pager"><span className="grow">{data.result.total.toLocaleString()}件を集計</span><small className="muted">値をクリックすると、もとのレコードを表示します</small></div>}
  </>
}

/** 数値をまとめる幅。入力し終わってから反映する。 */
function StepInput({ label, value, onChange }: { label: string; value: string; onChange: (v: string) => void }) {
  const [text, setText] = useState(value)
  useEffect(() => setText(value), [value])
  const commit = () => { const v = text.normalize('NFKC').replace(/[,\s]/g, ''); if (v !== value && (v === '' || Number(v) > 0)) onChange(v); else setText(value) }
  return <input className="num step" inputMode="decimal" aria-label={label} title={label} placeholder="幅" value={text} onChange={e => setText(e.target.value)} onBlur={commit} onKeyDown={e => { if (e.key === 'Enter' && !e.nativeEvent.isComposing) commit() }} />
}
