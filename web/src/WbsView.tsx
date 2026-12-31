import { useEffect, useLayoutEffect, useMemo, useState, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react'
import { get, type Field, type Obj, type RecPage, type Value, type Values, type WbsConfig } from './api'
import { fromDay, localMidnight, toDay, weekday } from './dates'
import { asValue, Display, isComputed, isNumeric, Mark, useValueText } from './fields'
import { localTime } from './format'
import { Icon } from './icons'
import { defaultWidth, useWidth, type ListProps } from './list'
import { Labeled, Pending, Popover, useLoad } from './ui'
import { shownFields, titleField } from './view'
import { average, build, flatten, isRatio, late, leaves, linePoint, planned, range, scales, span, ticks, type Node } from './wbs'

const ROW = 32, HEAD = 48, NAME = 260, PAGE = 1000, MOST = 2000
const isTime = (f: Field) => ['date', 'datetime'].includes(asValue(f).type)
const toSelf = (object: Obj, f: Field) => f.type === 'relation' && f.options.targetObjectId === object.id
const percent = (n: number | null) => (n === null ? '―' : `${Math.round(n * 100)}%`)
const slash = (n: number) => fromDay(n).replaceAll('-', '/')

/** 項目の名前から、WBSに使う項目を推し量る。設定するまでは、これで表示する。 */
function guess(object: Obj): WbsConfig {
  const find = (re: RegExp, ok: (f: Field) => boolean) => object.fields.find(f => ok(f) && re.test(f.label))?.id
  const times = object.fields.filter(isTime).filter(f => !f.options.auto)
  const start = find(/開始|着手|start|from/i, isTime) ?? times[0]?.id
  return {
    start, end: find(/終了|完了|期限|期日|納期|end|due/i, f => isTime(f) && f.id !== start) ?? times.find(f => f.id !== start)?.id,
    progress: find(/進捗|達成|完了率|progress/i, f => isNumeric(asValue(f).type)),
    tree: find(/親|上位|parent/i, f => toSelf(object, f)), depends: find(/先行|前提|depend/i, f => toSelf(object, f)),
  }
}

interface Dragging { id: string; start: number; end: number; progress: number | null; saving?: boolean }

export function WbsView(p: ListProps & { empty: ReactNode }) {
  const { object, schema, look, patch, url, loaded, revision, open, save, editable, recordId } = p
  const config = useMemo(() => look.wbs ?? guess(object), [look.wbs, object])
  const scale = config.scale ?? 'week', px = scales[scale]
  const field = (id?: string) => object.fields.find(f => f.id === id)
  const start = field(config.start), end = field(config.end), progress = field(config.progress), tree = field(config.tree)
  const set = (c: Partial<WbsConfig>) => patch({ wbs: { ...config, scale, ...c } })

  const extra: Record<string, string> = look.sort.length ? {} : { sort: JSON.stringify([...(start ? [{ field: start.id }] : []), { field: 'createdAt' }]) }
  const { data, error, setData } = useLoad(async () => {
    const page = await get<RecPage>(url('records', { ...extra, limit: String(PAGE) }))
    if (page.total <= PAGE) return page
    const next = await get<RecPage>(url('records', { ...extra, limit: String(PAGE), offset: String(PAGE) }))
    const seen = new Set(page.records.map(r => r.id)) // 読み込みの間に追加されると、重なることがある
    return { ...page, records: [...page.records, ...next.records.filter(r => !seen.has(r.id))], refs: { ...page.refs, ...next.refs } }
  }, [url, extra.sort, revision, schema.version])
  useEffect(() => { if (data) loaded(data.total, data.refs) }, [data, loaded])

  const [closed, setClosed] = useState<Set<string>>(new Set())
  const [setup, setSetup] = useState<HTMLElement>()
  const [drag, setDrag] = useState<Dragging>()
  const [pane, setPane] = useState<number>() // 左の表の幅。決めていなければ内容に合わせる
  const [box, room, el] = useWidth()
  const [scroll, setScroll] = useState({ top: 0, left: 0, height: 600 })
  const today = toDay(localTime(new Date().toISOString()))

  const integer = !!progress && (asValue(progress).type === 'integer' || !progress.options.scale)
  const ratio = useMemo(() => isRatio(integer, progress ? (data?.records ?? []).map(r => r.values[progress.id]) : []), [data, integer, progress])
  const roots = useMemo(() => build(data?.records ?? [], config, tree && (toSelf(object, tree) ? 'parent' : 'group'), {
    ratio, day: v => (typeof v !== 'string' || !v ? null : toDay(v.length > 10 ? localTime(v) : v)),
  }), [data, config, tree, object, ratio])
  const rows = useMemo(() => flatten(roots, closed), [roots, closed])
  const work = useMemo(() => leaves(roots), [roots])
  const [from, to] = useMemo(() => range(work, today), [work, today])
  const { top, bottom } = useMemo(() => ticks(from, to, scale), [from, to, scale])
  const chart = (to - from) * px

  const columns = look.columns.length ? shownFields(object, look).filter(f => f !== titleField(object)) : [start, end, progress].filter(f => !!f)
  const widthOf = (f: Field) => look.widths[f.id] ?? (f === progress ? 70 : asValue(f).type === 'date' ? 104 : defaultWidth(f, asValue(f).type))
  const natural = NAME + columns.reduce((a, f) => a + widthOf(f), 0)
  const left = Math.min(pane ?? Math.min(natural, Math.max(180, room * 0.6)), Math.max(120, room - 80))
  const view = Math.max(0, room - left)

  // 表示の中心になる日付を覚えておき、目盛りや期間が変わっても同じ場所を見せる
  const [focus] = useState<{ day?: number }>({})
  const ready = !!data && room > 0
  useLayoutEffect(() => {
    if (!el || !ready) return
    const first = work.reduce((a, n) => Math.min(a, n.start ?? Infinity), Infinity), last = work.reduce((a, n) => Math.max(a, n.end ?? -Infinity), -Infinity)
    focus.day ??= Number.isFinite(first) && (today < first || today > last) ? first : today
    el.scrollLeft = (focus.day - from) * px - view / 3
  }, [el, ready, px, from]) // eslint-disable-line react-hooks/exhaustive-deps
  const onScroll = () => {
    if (!el) return
    focus.day = from + (el.scrollLeft + view / 3) / px
    setScroll({ top: el.scrollTop, left: el.scrollLeft, height: el.clientHeight })
  }

  if (!object.fields.some(isTime)) return <div className="empty">WBSで表示するには、日付か日時の項目が必要です。{p.app.canManage && <a href={`#/apps/${p.app.id}/${object.id}/settings`}>項目の設定</a>}{p.app.canManage && 'から、開始日と終了日を追加してください。'}</div>
  if (!data) return <Pending error={error} />

  const can = (f?: Field) => editable && !!f && !isComputed(f) && !f.readOnly
  const shown = (n: Node) => (drag?.id === n.id ? { ...n, ...drag } : n)
  /** 日付を動かした後の値。日時の項目は、時刻を変えない。 */
  const moved = (f: Field, old: Value, day: number, was: number): Value => {
    if (asValue(f).type === 'date') return fromDay(day)
    if (typeof old !== 'string') return localMidnight(fromDay(day))
    const d = new Date(old)
    d.setDate(d.getDate() + day - was)
    return d.toISOString()
  }
  const begin = (n: Node, kind: 'move' | 'start' | 'end' | 'progress') => (e: ReactPointerEvent<HTMLElement>) => {
    if (e.button || drag || !n.rec) return
    e.stopPropagation()
    const target = e.currentTarget, x0 = e.clientX
    const own = { s: !!start && !!n.rec.values[start.id], e: !!end && !!n.rec.values[end.id] }
    const allowed = kind === 'progress' ? can(progress) : !n.rolled && (kind === 'start' ? can(start) : kind === 'end' ? can(end) : (!own.s || can(start)) && (!own.e || can(end)) && editable)
    const from0: Dragging = { id: n.id, start: n.start!, end: n.end!, progress: n.progress }
    let cur = from0, dragged = false
    target.setPointerCapture(e.pointerId)
    const move = (m: PointerEvent) => {
      if (!allowed || n.rec!.action === 'DELETE' || (!dragged && Math.abs(m.clientX - x0) < 4)) return
      dragged = true
      const d = Math.round((m.clientX - x0) / px)
      cur = kind === 'move' ? { ...from0, start: from0.start + d, end: from0.end + d }
        : kind === 'start' ? { ...from0, start: Math.min(from0.start + d, from0.end) }
        : kind === 'end' ? { ...from0, end: Math.max(from0.end + d, from0.start) }
        : { ...from0, progress: Math.min(1, Math.max(0, Math.round(((from0.progress ?? 0) + (m.clientX - x0) / (span(n) * px)) * 20) / 20)) }
      setDrag(cur)
    }
    const finish = async (ok: boolean) => {
      target.removeEventListener('pointermove', move)
      target.removeEventListener('pointerup', up)
      target.removeEventListener('pointercancel', cancel)
      if (!dragged) { setDrag(undefined); if (ok) open(n.id); return }
      const values: Values = {}, old = n.rec!.values
      if (cur.start !== from0.start && start && (kind === 'start' || own.s)) values[start.id] = moved(start, old[start.id], cur.start, from0.start)
      if (cur.end !== from0.end && end && (kind === 'end' || own.e)) values[end.id] = moved(end, old[end.id], cur.end, from0.end)
      if (cur.progress !== from0.progress && progress) values[progress.id] = ratio ? cur.progress!.toFixed(Math.min(2, progress.options.scale ?? 2)) : String(Math.round(cur.progress! * 100))
      if (!ok || !Object.keys(values).length) return setDrag(undefined)
      setDrag({ ...cur, saving: true })
      const page = await save(n.rec!, values)
      if (page && page !== 'stale') setData(d => d && { ...d, records: d.records.map(r => (r.id === n.id ? page.records[0]! : r)), refs: { ...d.refs, ...page.refs } })
      setDrag(undefined)
    }
    const up = () => void finish(true), cancel = () => void finish(false)
    target.addEventListener('pointermove', move)
    target.addEventListener('pointerup', up)
    target.addEventListener('pointercancel', cancel)
  }

  const nameOf = (n: Node) => (n.rec ? n.rec.title || '(無題)' : undefined)
  const x = (day: number) => (day - from) * px
  const firstRow = Math.max(0, Math.floor(scroll.top / ROW) - 6), lastRow = Math.min(rows.length, Math.ceil((scroll.top + scroll.height) / ROW) + 6)
  const seen = (a: number, b: number) => b >= scroll.left - 400 && a <= scroll.left + view + 400
  const at = new Map(rows.map((n, i) => [n.id, i]))
  const arrows = config.depends ? rows.flatMap((n, i) => {
    const j = at.get(String(n.rec?.values[config.depends!] ?? '')), before = j === undefined ? undefined : shown(rows[j]!), after = shown(n)
    if (j === undefined || j === i || !before || before.start === null || after.start === null || Math.max(i, j) < firstRow || Math.min(i, j) > lastRow) return []
    const x1 = x(before.start + span(before)), y1 = j * ROW + ROW / 2, x2 = x(after.start), y2 = i * ROW + ROW / 2, turn = y2 > y1 ? 1 : -1
    const path = x2 - x1 >= 12 ? `M${x1} ${y1}H${x1 + 6}V${y2}H${x2 - 1}` : `M${x1} ${y1}h6V${y2 - (turn * ROW) / 2}H${x2 - 8}V${y2}H${x2 - 1}`
    return [<path key={n.id} d={path} className={after.start < before.start + span(before) ? 'bad' : ''} markerEnd={`url(#${after.start < before.start + span(before) ? 'wbs-bad' : 'wbs-arrow'})`} />]
  }) : []
  const line = config.line && progress ? rows.flatMap((n, i) => {
    if (n.children.length && !closed.has(n.id)) return []
    const day = linePoint(shown(n), today)
    return day === null ? [] : [`${x(day)},${i * ROW + ROW / 2}`]
  }) : []
  const parents = rows.filter(n => n.children.length)
  const undated = work.filter(n => n.start === null).length, delays = work.filter(n => late(n, today)).length
  const saturday = x(from + ((6 - weekday(from) + 7) % 7))
  const everyone = (list: Node[]): Node[] => list.flatMap(n => (n.children.length ? [n, ...everyone(n.children)] : []))

  return <>
    <div className="viewbar">
      <button aria-haspopup="dialog" aria-expanded={!!setup} onClick={e => setSetup(setup ? undefined : e.currentTarget)}>WBSの設定</button>
      <div className="segment" role="group" aria-label="目盛り">{([['day', '日'], ['week', '週'], ['month', '月']] as const).map(([v, label]) => <button key={v} aria-pressed={scale === v} onClick={() => set({ scale: v })}>{label}</button>)}</div>
      <button onClick={() => { if (el) el.scrollLeft = x(today) - view / 3 }}>今日へ移動</button>
      {(parents.length > 0 || closed.size > 0) && <><button onClick={() => setClosed(new Set())}>すべて開く</button><button onClick={() => setClosed(new Set(everyone(roots).map(n => n.id)))}>すべて閉じる</button></>}
      <span className="grow" />
      {progress && <span title="日数で重みを付けた平均。予定は、昨日までに終わっているはずの割合です">予定 <b>{percent(planned(work, today))}</b> / 実績 <b>{percent(average(work))}</b></span>}
      {delays > 0 && progress && <span className="chip c-red">遅れ {delays}件</span>}
      {undated > 0 && <small className="muted">日付なし {undated}件</small>}
    </div>
    {error !== undefined && <Pending error={error} />}
    {data.total > data.records.length && <p className="notice change slim">{data.total.toLocaleString()}件のうち、先頭の{MOST.toLocaleString()}件を表示しています。条件で絞り込んでください。</p>}
    {data.total === 0 ? <div className="empty">{p.empty}</div> : <div className={'scroll wbs' + (drag ? ' dragging' : '')} ref={box} onScroll={onScroll}>
      <div className="wbs-inner" style={{ width: left + chart, height: HEAD + rows.length * ROW }}>
        <div className="wbs-head" style={{ height: HEAD }}>
          <div className="wbs-left" style={{ width: left }}><span style={{ width: NAME }}>作業</span>{columns.map(f => <span key={f.id} style={{ width: widthOf(f) }} className={isNumeric(asValue(f).type) ? 'num' : ''}>{f.label}</span>)}
            <i className="grip" title="ドラッグで幅を変更" onPointerDown={e => {
              const g = e.currentTarget, x0 = e.clientX
              e.preventDefault(); g.setPointerCapture(e.pointerId)
              const move = (m: PointerEvent) => setPane(Math.min(natural, Math.max(120, left + m.clientX - x0)))
              g.addEventListener('pointermove', move)
              g.addEventListener('lostpointercapture', () => g.removeEventListener('pointermove', move), { once: true })
            }} onDoubleClick={() => setPane(undefined)} /></div>
          <div className="wbs-scale" style={{ width: chart }}>
            {[top, bottom].map((list, i) => <div key={i}>{list.filter(t => seen(x(t.from), x(t.to))).map(t => <span key={t.from} style={{ left: x(t.from), width: (t.to - t.from) * px }}
              className={i && scale === 'day' ? (weekday(t.from) === 0 ? 'sun' : weekday(t.from) === 6 ? 'sat' : '') + (t.from === today ? ' today' : '') : ''}><b style={i ? undefined : { left: left + 6 }}>{(t.to - t.from) * px < 20 ? '' : t.label}</b></span>)}</div>)}
          </div>
        </div>
        <div className="wbs-back" style={{ left, width: chart, top: HEAD, ...(scale !== 'month' && { backgroundImage: `linear-gradient(90deg, var(--weekend) ${2 * px}px, transparent 0)`, backgroundSize: `${7 * px}px 100%`, backgroundPositionX: saturday }) }}>
          {bottom.filter(t => (scale !== 'day' || isFirst(t.from)) && seen(x(t.from), x(t.to))).map(t => <i key={t.from} style={{ left: x(t.from) }} />)}</div>
        {rows.slice(firstRow, lastRow).map((n, k) => {
          const i = firstRow + k, d = shown(n), isLate = !!progress && late(d, today), title = nameOf(n)
          return <div key={n.id} className={`wbs-row ${n.id === recordId ? 'current' : ''} ${n.children.length ? 'parent' : ''} ${n.rec?.action ? 'row-' + n.rec.action.toLowerCase() : ''}`} style={{ top: HEAD + i * ROW, height: ROW }}>
            <div className="wbs-left" style={{ width: left }}>
              <span className="wbs-name" style={{ width: NAME, paddingLeft: 6 + n.depth * 16 }}>
                {n.children.length ? <button className={'icon' + (closed.has(n.id) ? ' closed' : '')} aria-expanded={!closed.has(n.id)} aria-label={`${title ?? 'まとまり'}の内訳`} onClick={() => setClosed(c => { const s = new Set(c); if (!s.delete(n.id)) s.add(n.id); return s })}><Icon name="chevron" /></button> : <i className="gap" />}
                <small className="muted">{n.no}</small>
                {n.rec ? <button className="link" title={title} onClick={() => open(n.id)}><Mark text={title!} /></button> : <strong><GroupName field={tree!} value={n.group} refs={data.refs} /> <small className="muted">{n.children.length}件</small></strong>}</span>
              {columns.map(f => <span key={f.id} style={{ width: widthOf(f) }} className={isNumeric(asValue(f).type) ? 'num' : ''}>
                {f === progress ? <span className={n.children.length ? 'muted' : ''}>{d.progress === null ? '' : percent(d.progress)}</span>
                  : (f === start || f === end) && (n.rolled || drag?.id === n.id) ? (d.start === null ? '' : <span className={n.rolled ? 'muted' : ''}><Display field={{ ...f, type: 'date' }} value={fromDay(f === start ? d.start : d.end!)} refs={{}} /></span>)
                  : n.rec && <Display field={f} value={n.rec.values[f.id]} refs={data.refs} />}</span>)}
            </div>
            {d.start !== null && <div className="wbs-bar-at" style={{ left: left + x(d.start), width: span(d) * px }}>
              <div role="button" tabIndex={n.rec ? 0 : -1} aria-label={`${title ?? 'まとまり'} ${slash(d.start)}〜${slash(d.end!)}${progress ? ' 進捗 ' + percent(d.progress) : ''}`}
                className={`bar${n.children.length ? ' summary' : ''}${isLate ? ' late' : ''}${(d.progress ?? 0) >= 1 ? ' complete' : ''}${drag?.id === n.id && drag.saving ? ' saving' : ''}`}
                title={`${title ?? ''}\n${slash(d.start)}〜${slash(d.end!)}(${span(d)}日)${progress ? `\n進捗 ${percent(d.progress)}` : ''}${isLate ? '\n遅れています' : ''}`.trim()}
                onPointerDown={begin(n, 'move')} onKeyDown={e => { if (n.rec && (e.key === 'Enter' || e.key === ' ')) { e.preventDefault(); open(n.id) } }}>
                {progress && <span className="done" style={{ width: percent(d.progress ?? 0) }} />}
                {n.rec && editable && n.rec.action !== 'DELETE' && <>
                  {!n.rolled && can(start) && <i className="h start" onPointerDown={begin(n, 'start')} />}{!n.rolled && can(end) && <i className="h end" onPointerDown={begin(n, 'end')} />}
                  {can(progress) && !n.children.length && <i className="h prog" style={{ left: percent(d.progress ?? 0) }} title="ドラッグで進捗を変更" onPointerDown={begin(n, 'progress')} />}</>}
              </div>
              <span className="bar-label">{title}{progress && d.progress !== null && ` ${percent(d.progress)}`}</span></div>}
          </div>
        })}
        <svg className="wbs-lines" style={{ left, top: HEAD }} width={chart} height={rows.length * ROW} aria-hidden="true">
          <defs>{['wbs-arrow', 'wbs-bad'].map(id => <marker key={id} id={id} viewBox="0 0 6 6" refX="5" refY="3" markerWidth="6" markerHeight="6" orient="auto"><path d="M0 0 6 3 0 6z" className={id} /></marker>)}</defs>
          <line x1={x(today)} x2={x(today)} y1={0} y2={rows.length * ROW} className="now" />
          <g className="arrows">{arrows}</g>
          {line.length > 0 && <polyline points={[`${x(today)},0`, ...line, `${x(today)},${rows.length * ROW}`].join(' ')} className="progress-line" />}
        </svg>
      </div>
    </div>}
    {setup && <Popover anchor={setup} label="WBSの設定" className="wbs-setup" onClose={() => setSetup(undefined)}>
      {([
        ['start', '開始', isTime], ['end', '終了(その日を含む)', isTime], ['progress', '進捗(0〜100、または0〜1)', (f: Field) => isNumeric(asValue(f).type)],
        ['tree', '階層', (f: Field) => !['multiselect', 'longtext'].includes(asValue(f).type)], ['depends', '先行作業', (f: Field) => toSelf(object, f)],
      ] as const).map(([k, label, ok]) => <Labeled key={k} label={label} hint={k === 'tree' ? 'このテーブルへの参照なら親の作業、ほかの項目なら同じ値でまとめます' : k === 'depends' && !object.fields.some(f => toSelf(object, f)) ? 'このテーブル自身を参照する項目を作ると選べます' : undefined}>
        <select value={config[k] ?? ''} onChange={e => set({ [k]: e.target.value || undefined })}><option value="">使わない</option>{object.fields.filter(ok).map(f => <option key={f.id} value={f.id}>{f.label}</option>)}</select></Labeled>)}
      <label className="check"><input type="checkbox" checked={!!config.line} disabled={!progress} onChange={e => set({ line: e.target.checked })} />進捗線(イナズマ線)を引く</label>
    </Popover>}
  </>
}

/** 月の1日かどうか。日単位の目盛りでは、月の境目だけに線を引く。 */
const isFirst = (day: number) => fromDay(day).endsWith('-01')

function GroupName({ field, value, refs }: { field: Field; value: Value; refs: Record<string, string> }) {
  const text = useValueText()
  if (value === null || value === undefined) return <span className="muted">(空)</span>
  return ['select', 'user'].includes(asValue(field).type) ? <Display field={field} value={value} refs={refs} /> : <>{text(field, value, refs)}</>
}

