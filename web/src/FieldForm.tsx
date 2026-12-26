import { useState } from 'react'
import { call, type Auto, type Choice, type ChoiceColor, type Field, type FieldOptions, type FieldType, type Rule, type Schema, type Obj, type Value } from './api'
import { asValue, Display, FieldInput, formatValue, isNumeric, normalize, typeLabels } from './fields'
import { FormulaInput, showFormula } from './Formula'
import { buildSequence, groupable, parseSequence, showable, type Period, type Sequence } from './sequence'
import { Form, Labeled, Modal, toast } from './ui'

/** ユーザー・参照・数式は、ほかの型との間で値を変換できない。 */
const movable = (t: FieldType) => t !== 'user' && t !== 'relation' && t !== 'formula'
const uniqueTypes: FieldType[] = ['text', 'integer', 'decimal', 'date', 'user', 'relation']
const isText = (t: FieldType) => t === 'text' || t === 'longtext'
const isTime = (t: FieldType) => t === 'date' || t === 'datetime'

const numberFormats: [string, string][] = [['', '標準(桁区切りあり)'], ['G/標準', '桁区切りなし'], ['#,##0', '整数'], ['#,##0.00', '小数2桁'], ['¥#,##0', '通貨(¥)'], ['#,##0"円"', '通貨(円)'],
  ['0%', 'パーセント'], ['0.0%', 'パーセント(小数1桁)'], ['#,##0;[赤]-#,##0', '負の数を赤'], ['#,##0;[赤]"▲"#,##0', '負の数を赤い▲'], ['#,##0,"千円"', '千円単位'], ['0000', '0で4桁にそろえる']]
const dateFormats: [string, string][] = [['', '標準'], ['yyyy/mm/dd', '年/月/日'], ['yyyy年m月d日', '年月日'], ['yyyy/mm/dd(aaa)', '曜日付き'], ['m/d(aaa)', '月日と曜日'], ['ggge年m月d日', '和暦'], ['ge.m.d', '和暦(略)'], ['yyyy年m月', '年月']]
const timeFormats: [string, string][] = [['', '標準'], ['yyyy年m月d日 h:mm', '年月日と時刻'], ['yyyy/mm/dd(aaa) hh:mm', '曜日付き'], ['m/d h:mm', '月日と時刻'], ['yyyy/mm/dd hh:mm:ss', '秒まで'], ['yyyy/mm/dd', '日付だけ'], ['h:mm', '時刻だけ'], ['ggge年m月d日 h:mm', '和暦']]
const textFormats: [string, string][] = [['', '標準'], ['@"様"', '後ろに文字を付ける'], ['"No."@', '前に文字を付ける']]
const formatsFor = (t: FieldType) => (isNumeric(t) ? numberFormats : t === 'date' ? dateFormats : t === 'datetime' ? timeFormats : isText(t) ? textFormats : [])

const patterns: [string, string][] = [['', '指定しない'], ['[^\\s@]+@[^\\s@]+\\.[^\\s@]+', 'メールアドレス'], ['https?://\\S+', 'URL'], ['0\\d{1,4}-?\\d{1,4}-?\\d{3,4}', '電話番号'], ['\\d{3}-?\\d{4}', '郵便番号'],
  ['[0-9]+', '半角数字'], ['[0-9A-Za-z]+', '半角英数字'], ['[ァ-ヶー・　 ]+', '全角カタカナ']]
const dynamic: Partial<Record<FieldType, [string, string]>> = { date: ['@today', '入力した日'], datetime: ['@now', '入力した日時'], user: ['@me', '入力した人'] }
const samples: Partial<Record<FieldType, string>> = { date: '2026-04-01', datetime: '2026-04-01T09:05:00', text: '山田', longtext: '山田' }
const autoTypes: FieldType[] = ['text', 'longtext', 'integer', 'decimal', 'boolean', 'date', 'datetime', 'user']
/** 自動で入れる式の例。最初のものを、選んだ直後の式にする。 */
const autoFormulas: Partial<Record<FieldType, [string, string][]>> = {
  text: [['連番', '"No." & TEXT(SEQ(), "0000")'], ['操作した人の名前', 'USERNAME()']],
  integer: [['連番', 'SEQ()'], ['年', 'YEAR(TODAY())']],
  date: [['今日', 'TODAY()'], ['月末', 'EOMONTH(TODAY(), 0)'], ['1週間後', 'TODAY() + 7']],
  datetime: [['現在の日時', 'NOW()']],
}
const OTHER = '\0'

/** 用意した候補から選ぶか、自由に入力する。 */
function Preset({ label, other, options, value, onChange, hint, show }: {
  label: string; other: string; options: [string, string][]; value: string; onChange: (v: string) => void; hint?: string; show?: (v: string, name: string) => string
}) {
  const [custom, setCustom] = useState(!options.some(([v]) => v === value))
  return <>
    <Labeled label={label}><select value={custom ? OTHER : value} onChange={e => { setCustom(e.target.value === OTHER); if (e.target.value !== OTHER) onChange(e.target.value) }}>
      {options.map(([v, name]) => <option key={v} value={v}>{show ? show(v, name) : name}</option>)}<option value={OTHER}>{other}</option></select></Labeled>
    {custom && <Labeled label={`${label}(${other})`} hint={hint}><input className="code" maxLength={500} value={value} onChange={e => onChange(e.target.value)} /></Labeled>}
  </>
}

/** 連番の数え方を選ぶ。式を直接書き換えて、ここで表せない形になったら出さない。 */
function SequenceForm({ value: s, onChange, type, on, fields, unique }: { value: Sequence; onChange: (s: Sequence) => void; type: FieldType; on: Auto['on']; fields: Field[]; unique: boolean }) {
  const set = (c: Partial<Sequence>) => onChange({ ...s, ...c })
  const groups = fields.filter(groupable), dates = fields.filter(f => isTime(f.type))
  const ranged = !!s.period || s.by.length > 0
  const canShow = !!s.period || fields.some(f => s.by.includes(f.label) && showable(f))
  const missing = fields.filter(f => s.by.includes(f.label) && !(s.show && type !== 'integer' && showable(f))).map(f => f.label)
  if (s.period && !(s.show && type !== 'integer')) missing.push('期間')
  return <fieldset className="sequence"><legend>連番の数え方</legend>
    <div className="row">
      <Labeled label="期間ごとに数え直す"><select value={s.period} onChange={e => set({ period: e.target.value as Period, date: e.target.value ? s.date : '', first: 4, show: type !== 'integer' && (!!e.target.value || s.by.length > 0) })}>
        <option value="">数え直さない</option><option value="year">年ごと</option><option value="fiscal">年度ごと</option><option value="month">月ごと</option><option value="day">日ごと</option></select></Labeled>
      {s.period === 'fiscal' && <Labeled label="年度の始まり"><select value={s.first} onChange={e => set({ first: Number(e.target.value) })}>{Array.from({ length: 12 }, (_, i) => <option key={i} value={i + 1}>{i + 1}月</option>)}</select></Labeled>}
      {s.period && <Labeled label="期間を決める日付"><select value={s.date} onChange={e => set({ date: e.target.value })}>
        <option value="">{on === 'create' ? 'レコードを作成した日' : '保存した日'}</option>{dates.map(f => <option key={f.id} value={f.label}>{f.label}</option>)}</select></Labeled>}
    </div>
    {groups.length > 0 && <div className="field"><span>同じ値のものごとに数える</span><div className="checks">{groups.map(f => <label className="check" key={f.id}>
      <input type="checkbox" checked={s.by.includes(f.label)} onChange={e => set({ by: groups.map(g => g.label).filter(l => (l === f.label ? e.target.checked : s.by.includes(l))), show: s.show || (type !== 'integer' && e.target.checked && showable(f)) })} />{f.label}</label>)}</div></div>}
    {type !== 'integer' && <div className="row">
      <Labeled label="番号の前の文字"><input maxLength={50} value={s.prefix} onChange={e => set({ prefix: e.target.value })} /></Labeled>
      <Labeled label="番号の桁数"><select value={s.digits} onChange={e => set({ digits: Number(e.target.value) })}>{Array.from({ length: Math.max(8, s.digits) }, (_, i) => <option key={i} value={i + 1}>{i === 0 ? 'そろえない' : `${i + 1}桁`}</option>)}</select></Labeled></div>}
    {type !== 'integer' && canShow && <label className="check"><input type="checkbox" checked={s.show} onChange={e => set({ show: e.target.checked })} />期間や項目の値を番号の前に付ける(2026-0001 など)</label>}
    {ranged && <small className="muted">{on === 'create' && (s.by.length > 0 || s.date) ? '作成したときの値で数えます。後から値を変えても、番号は変わりません。' : ''}{(s.by.length > 0 || s.date) && '値が空のものは、空のものどうしで数えます。'}</small>}
    {unique && missing.length > 0 && <small className="err" role="alert">番号に{missing.map(l => `「${l}」`).join('')}が含まれないため、範囲が違うと同じ番号になり、「値の重複を禁止する」で保存できなくなります。</small>}
  </fieldset>
}

const colors: [ChoiceColor | '', string][] = [['', '色なし'], ['red', '赤'], ['orange', '橙'], ['yellow', '黄'], ['green', '緑'], ['blue', '青'], ['purple', '紫'], ['gray', '灰']]

export function FieldForm({ base, dev, schema, object, field, onClose, saved }: { base: string; dev: boolean; schema: Schema; object: Obj; field?: Field; onClose: () => void; saved: () => Promise<void> }) {
  const was = field?.options ?? {}
  const [label, setLabel] = useState(field?.label ?? '')
  const [type, setTypeOnly] = useState<FieldType>(field?.type ?? 'text')
  const [required, setRequired] = useState(field?.required ?? false)
  const [unique, setUnique] = useState(field?.unique ?? false)
  const [scale, setScale] = useState(was.scale ?? (field ? 0 : 2))
  const [target, setTarget] = useState(was.targetObjectId ?? schema.objects[0]?.id ?? '')
  const [notify, setNotify] = useState(was.notify ?? false)
  const [choices, setChoices] = useState<Choice[]>(was.choices ?? [{ id: '', label: '' }])
  const [formula, setFormula] = useState(showFormula(was.formula ?? '', object.fields))
  const [result, setResult] = useState(was.result)
  const [format, setFormat] = useState(was.format ?? '')
  const [initial, setInitial] = useState<Value>(was.default ?? null)
  const [rule, setRuleOnly] = useState<Rule>({ ...was.rule, formula: showFormula(was.rule?.formula ?? '', object.fields) })
  const [auto, setAuto] = useState<Auto | undefined>(was.auto && { ...was.auto, formula: showFormula(was.auto.formula ?? '', object.fields) })
  const setRule = (r: Rule) => setRuleOnly({ ...rule, ...r })
  const newAuto = (t: FieldType): Auto => ({ on: auto?.on ?? 'create', fill: auto?.fill ?? true, formula: autoFormulas[t]?.[0]?.[1] ?? '' })
  const setType = (t: FieldType) => { // 型に合わない設定は残さない
    setTypeOnly(t); setFormat(''); setInitial(null); setFixedMode(false); setRuleOnly({ formula: rule.formula, message: rule.message })
    setAuto(auto && autoTypes.includes(t) ? newAuto(t) : undefined)
    if (t === 'decimal' && scale < 1) setScale(2)
  }
  const fixed = !!field && !dev
  const isUnique = unique && uniqueTypes.includes(type)
  const known = choices.filter(c => c.id || c.label.trim())
  /** 設定中の内容での項目。新しい選択肢はまだIDがないので、名前を代わりに使う。 */
  const draft: Field = { id: field?.id ?? '', label: label || '値', type, required, unique, options: { scale, choices: known.map(c => ({ id: c.id || c.label.trim(), label: c.label, color: c.color })), result } }
  const kind = asValue(draft).type
  const formats = type === 'formula' && !result ? [] : formatsFor(kind) // 数式は、結果の型が分かってから選べるようにする
  const example = (f: string) => {
    const sample = !isNumeric(kind) ? samples[kind] : f.includes('%') ? '0.125' : f.includes(';') ? '-1234.5' : f === '0000' ? '42' : '1234.5'
    const shown = sample && formatValue({ ...draft, options: { ...draft.options, format: f } }, sample)
    return shown ? ` 例: ${shown.text}` : ''
  }
  const picked = Array.isArray(initial) ? initial.filter(v => draft.options.choices!.some(c => c.id === v)) : type === 'select' && !draft.options.choices!.some(c => c.id === initial) ? null : initial
  const others = object.fields.filter(f => f.id !== field?.id)
  const seq = auto && (type === 'text' || type === 'integer') ? parseSequence(auto.formula ?? '', type, others) : undefined
  const usesSeq = /seq\s*\(/i.test((auto?.formula ?? '').normalize('NFKC'))
  const save = async () => {
    // 書き換えていない式は、保存してあるもの(IDでの表記)をそのまま送る。同時に項目名を変えても通るように
    const source = (text: string, saved = '') => (text === showFormula(saved, object.fields) ? saved : text)
    const cleaned = Object.fromEntries(Object.entries({ ...rule, formula: source(rule.formula ?? '', was.rule?.formula) }).filter(([, v]) => normalize(v as Value) !== null && v !== 0)) as Rule
    const options: FieldOptions = {
      scale, targetObjectId: target, notify, choices: known, formula: source(formula, was.formula), format,
      auto: auto && { on: auto.on, fill: auto.fill, formula: source(auto.formula ?? '', was.auto?.formula), start: usesSeq ? auto.start : undefined },
      default: auto || type === 'relation' || type === 'formula' || isUnique ? null : normalize(picked), rule: auto || type === 'formula' ? undefined : cleaned,
    }
    const done = await call<{ warnings?: string[] | null }>(field ? 'PUT' : 'POST', `${base}/fields${field ? '/' + field.id : ''}`, { label, type, required: required && !auto, unique: isUnique, options })
    done.warnings?.forEach(toast)
    await saved(); onClose()
  }
  const now = dynamic[type]
  const mode = initial === null ? 'none' : now && initial === now[0] ? 'dynamic' : 'fixed'
  const [fixedMode, setFixedMode] = useState(mode === 'fixed')
  const plain: Field = { ...draft, label: '初期値' }
  return (
    <Modal title={field ? '項目を編集' : '項目を追加'} onClose={onClose} wide={type === 'formula' || !!auto}>
      <Form submit="保存" onSubmit={save}>
        <Labeled label="項目名" required><input required autoFocus value={label} onChange={e => setLabel(e.target.value)} /></Labeled>
        <Labeled label="型" hint={!field ? undefined : !movable(field.type) ? 'この型は変更できません' : fixed ? '型の変更は開発ブランチで行えます' : '既存の値は新しい型に変換します'}><select disabled={fixed || (!!field && !movable(field.type))} value={type} onChange={e => setType(e.target.value as FieldType)}>
          {Object.entries(typeLabels).filter(([k]) => !field || k === field.type || movable(k as FieldType)).map(([k, v]) => <option key={k} value={k}>{v}</option>)}</select></Labeled>
        {type === 'formula' && <>
          <FormulaInput label="式" value={formula} onChange={setFormula} fields={object.fields} url={`${base}/formula`} fieldId={field?.id} scale={scale} placeholder="[単価] * [数量]"
            onResult={t => { if (formatsFor(t) !== formatsFor(result ?? t)) setFormat(''); setResult(t) }} />
          <Labeled label="小数桁数" hint="結果が数値のとき、この桁数に四捨五入します"><input type="number" min={0} max={8} value={scale} onChange={e => setScale(Number(e.target.value))} /></Labeled></>}
        {type === 'decimal' && <Labeled label="小数桁数" hint={fixed ? '桁数の変更は開発ブランチで行えます' : undefined}><input type="number" min={1} max={8} disabled={fixed} value={scale} onChange={e => setScale(Number(e.target.value))} /></Labeled>}
        {type === 'relation' && <Labeled label="参照先のテーブル"><select disabled={!!field} value={target} onChange={e => setTarget(e.target.value)}>{schema.objects.map(o => <option key={o.id} value={o.id}>{o.label}</option>)}</select></Labeled>}
        {(type === 'select' || type === 'multiselect') && <fieldset><legend>選択肢</legend>{choices.map((c, i) => <div className="row" key={i}>
          <input aria-label={`選択肢${i + 1}`} value={c.label} onChange={e => setChoices(choices.map((x, j) => (j === i ? { ...x, label: e.target.value } : x)))} />
          <select className={'swatch' + (c.color ? ' c-' + c.color : '')} aria-label={`選択肢${i + 1}の色`} value={c.color ?? ''} onChange={e => setChoices(choices.map((x, j) => (j === i ? { ...x, color: (e.target.value || undefined) as ChoiceColor | undefined } : x)))}>
            {colors.map(([v, name]) => <option key={v} value={v}>{name}</option>)}</select>
          <button type="button" className="icon" aria-label={`選択肢${i + 1}を削除`} onClick={() => setChoices(choices.filter((_, j) => j !== i))}>✕</button></div>)}
          <button type="button" onClick={() => setChoices([...choices, { id: '', label: '' }])}>+ 選択肢を追加</button></fieldset>}
        {autoTypes.includes(type) && <Labeled label="値の入れ方" hint={auto ? '入力はできず、保存するときに決まった値が残ります' : undefined}>
          <select value={auto?.on ?? ''} onChange={e => setAuto(e.target.value ? { ...(auto ?? newAuto(type)), on: e.target.value as Auto['on'] } : undefined)}>
            <option value="">人が入力する</option><option value="create">自動: 作成したときに入れる</option><option value="save">自動: 作成したときと、変更するたびに入れる</option></select></Labeled>}
        {auto && <>
          {type === 'user' ? <p className="muted">{auto.on === 'create' ? '作成した人' : '最後に変更した人'}が入ります。</p> : <>
            {autoFormulas[type] && <div className="inserts">例:{autoFormulas[type].map(([name, src]) => <button type="button" key={name} onClick={() => setAuto({ ...auto, formula: src })}>{name}</button>)}</div>}
            {seq && <SequenceForm value={seq} onChange={s => setAuto({ ...auto, formula: buildSequence(s, type, others) })} type={type} on={auto.on} fields={others} unique={isUnique} />}
            <FormulaInput label="入れる値(式)" value={auto.formula ?? ''} onChange={v => setAuto({ ...auto, formula: v })} fields={object.fields} url={`${base}/formula`} fieldId={field?.id} scale={scale}
              auto={{ type, label, on: auto.on, start: usesSeq ? auto.start : undefined }} />
            {auto.on === 'save' && <small className="muted">式の中でこの項目自身を使うと、変更する前の値になります。例: {'IF([状態] = "完了", IF([完了日] = "", TODAY(), [完了日]), "")'}</small>}
            {usesSeq && <Labeled label="連番の開始番号" hint={auto.on === 'save' ? '変更するたびに新しい番号になります。番号を変えたくないときは「作成したときに入れる」を選んでください' : seq && (seq.period || seq.by.length) ? '範囲ごとに、この番号から数えます。すでに番号が進んでいる範囲は、大きい方から続けます' : 'すでに番号が進んでいるときは、大きい方から続けます'}>
              <input type="number" min={1} step={1} value={auto.start || 1} onChange={e => setAuto({ ...auto, start: Number(e.target.value) })} /></Labeled>}
          </>}
          <label className="check"><input type="checkbox" checked={!!auto.fill} onChange={e => setAuto({ ...auto, fill: e.target.checked })} />すでにあるレコードの空欄にも入れる({auto.on === 'create' ? '作成した日時と人をもとに、作成した順で' : '最後に変更した日時と人をもとに'})</label></>}
        {type === 'user' && !auto && <label className="check"><input type="checkbox" checked={notify} onChange={e => setNotify(e.target.checked)} />設定された人に通知する</label>}
        {type !== 'boolean' && type !== 'formula' && !auto && <label className="check"><input type="checkbox" checked={required} onChange={e => setRequired(e.target.checked)} />必須にする</label>}
        {uniqueTypes.includes(type) && <label className="check"><input type="checkbox" checked={unique} onChange={e => setUnique(e.target.checked)} />値の重複を禁止する</label>}

        {formats.length > 0 && <Preset key={kind} label="表示形式" other="書式を入力" options={formats} value={format} onChange={setFormat}
          show={(v, name) => name + (v && example(v))} hint={`Excel の書式記号で指定します。${example(format).trim()}`} />}

        {type !== 'relation' && type !== 'formula' && !auto && !isUnique && <div className="field"><span>初期値</span>
          {now && <select aria-label="初期値の決め方" value={mode === 'dynamic' ? 'dynamic' : fixedMode ? 'fixed' : 'none'} onChange={e => { setFixedMode(e.target.value === 'fixed'); setInitial(e.target.value === 'dynamic' ? now[0] : null) }}>
            <option value="none">なし</option><option value="dynamic">{now[1]}</option><option value="fixed">指定する</option></select>}
          {(!now || (fixedMode && mode !== 'dynamic')) && <FieldInput key={type} appId="" field={plain} value={picked} refs={{}} onChange={setInitial} />}
          <small className="muted">新しく作るレコードに、あらかじめ入れておきます</small></div>}

        {type !== 'formula' && !auto && <details open={!!was.rule}><summary>入力規則</summary><div className="stack">
          {(isNumeric(type) || isTime(type)) && <div className="row">{(['min', 'max'] as const).map(k => {
            const name = k === 'min' ? (isTime(type) ? 'この日以降' : '最小値') : isTime(type) ? 'この日以前' : '最大値'
            return <div className="field" key={k + type}><span>{name}</span><FieldInput appId="" field={{ ...draft, label: name }} value={rule[k] ?? null} refs={{}} onChange={v => setRule({ [k]: v })} /></div>
          })}</div>}
          {isText(type) && <>
            <div className="row">{(['minLength', 'maxLength'] as const).map(k => <Labeled key={k} label={k === 'minLength' ? '最小の文字数' : '最大の文字数'}>
              <input type="number" min={0} value={rule[k] || ''} onChange={e => setRule({ [k]: Number(e.target.value) })} /></Labeled>)}</div>
            <Preset label="形式" other="正規表現で指定" options={patterns} value={rule.pattern ?? ''} onChange={v => setRule({ pattern: v })} hint="値の全体がこの正規表現に一致する必要があります" /></>}
          <FormulaInput label="条件(数式)" value={rule.formula ?? ''} onChange={v => setRule({ formula: v })} fields={object.fields.filter(f => f.id !== field?.id)} placeholder={isTime(type) ? `[${label || 'この項目'}] >= [開始日]` : `[${label || 'この項目'}] <= [上限]`} />
          <Labeled label="合わないときの説明" hint="空なら、規則の内容をそのまま表示します"><input maxLength={200} value={rule.message ?? ''} onChange={e => setRule({ message: e.target.value })} /></Labeled>
          <small className="muted">空の値には適用しません。空を許さないときは「必須にする」を選んでください。</small>
        </div></details>}
      </Form>
    </Modal>
  )
}

/** 項目の一覧に出す、設定の要約。 */
export function FieldSummary({ field: f, fields }: { field: Field; fields: Field[] }) {
  const o = f.options
  return <>{[f.required && '必須', f.unique && '重複禁止', o.rule && '入力規則'].filter(Boolean).join('・')}
    {o.auto && <div>自動({o.auto.on === 'create' ? '作成時' : '変更のたび'}): {o.auto.formula ? <code>= {showFormula(o.auto.formula, fields)}</code> : '操作した人'}</div>}
    {o.default !== undefined && o.default !== null && <div>初期値: {dynamic[f.type]?.[0] === o.default ? dynamic[f.type]![1] : <Display field={f} value={o.default} refs={{}} />}</div>}
    {o.format && <div>表示: <code>{o.format}</code></div>}
    {o.formula && <div><code>= {showFormula(o.formula, fields)}</code></div>}</>
}
