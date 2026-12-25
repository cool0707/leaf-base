import { useEffect, useRef, useState } from 'react'
import { call, type Field, type FieldType, type Value } from './api'
import { Display, typeLabels } from './fields'
import { message } from './ui'

/** 保存した式の {ID} を [項目名] に直す。" " の中はそのまま。 */
export const showFormula = (src: string, fields: Field[]) =>
  src.replace(/"(?:[^"]|"")*"|\{([^{}]+)\}/g, (all, id?: string) => (id ? `[${(fields.find(f => f.id === id)?.label ?? id).replace(/]/g, ']]')}]` : all))

/** 式に使えない型 */
const usable = (f: Field) => f.type !== 'user' && f.type !== 'relation'

const help: [string, string, string][] = [
  ['+ - * / ^ %', '[単価] * [数量] * 110%', '四則演算、べき乗、パーセント。日付には日数を足し引きできます'],
  ['= <> < <= > >=', '[数量] >= 10', '比較。空かどうかは [項目] = "" で調べられます'],
  ['&', '[姓] & " " & [名]', '文字列をつなげる'],
  ['IF', 'IF([数量] >= 10, "まとめ買い", "")', '条件で値を分ける'],
  ['IFS', 'IFS([点数] >= 80, "A", [点数] >= 60, "B", TRUE, "C")', '複数の条件を順に調べる'],
  ['SWITCH', 'SWITCH([状態], "完了", 1, 0)', '値ごとに結果を決める'],
  ['AND / OR / NOT', 'AND([数量] > 0, [単価] > 0)', '条件を組み合わせる'],
  ['IFERROR', 'IFERROR([合計] / [件数], 0)', '計算できないときの値'],
  ['ISBLANK', 'ISBLANK([納期])', '空なら TRUE'],
  ['SUM / AVERAGE / MIN / MAX', 'SUM([4月], [5月], [6月])', '空を除いて集計する'],
  ['ROUND / ROUNDUP / ROUNDDOWN', 'ROUNDDOWN([小計] * 10%, 0)', '四捨五入・切り上げ・切り捨て'],
  ['INT / ABS / MOD', 'MOD([番号], 2)', '整数にする・絶対値・余り'],
  ['LEFT / RIGHT / MID', 'LEFT([郵便番号], 3)', '文字列の一部'],
  ['LEN / FIND / CONTAINS', 'CONTAINS([件名], "至急")', '文字数・位置・含むかどうか'],
  ['TRIM / UPPER / LOWER', 'UPPER([コード])', '前後の空白を除く・大文字・小文字'],
  ['SUBSTITUTE', 'SUBSTITUTE([電話], "-", "")', '文字列の置き換え'],
  ['CONCAT / VALUE', 'VALUE([数量の文字列])', 'つなげる・数値にする'],
  ['TEXT', 'TEXT([受付日], "yyyy年m月")', '表示形式を付けて文字列にする'],
  ['TODAY / NOW', '[納期] - TODAY()', '今日の日付・現在の日時'],
  ['DATE', 'DATE(2026, 4, 1)', '年月日から日付を作る'],
  ['YEAR / MONTH / DAY / WEEKDAY', 'WEEKDAY([受付日]) = 1', '日付の一部。曜日は日曜が 1'],
  ['FISCALYEAR', 'FISCALYEAR([受付日])', '年度。4月以外に始まるときは FISCALYEAR([受付日], 10) のように月を指定します'],
  ['HOUR / MINUTE', 'HOUR([受付日時])', '時刻の一部'],
  ['EDATE / EOMONTH', 'EOMONTH([請求日], 1)', '何か月後の日・月末'],
  ['DATEDIF', 'DATEDIF([入社日], TODAY(), "Y")', '期間。"Y" 年、"M" 月、"D" 日、"YM"、"MD"'],
]

/** 自動で入れる式でだけ使える関数 */
const autoHelp: typeof help = [
  ['SEQ', '"R-" & TEXT(SEQ(), "0000")', '1から順に増える番号。消したレコードの番号は再び使いません'],
  ['SEQ(区分, …)', 'SEQ([顧客], FISCALYEAR(TODAY()))', '区分ごとに1から数える。ユーザーと参照の項目も区分にできます'],
  ['USERNAME', 'USERNAME()', '操作した人の表示名'],
]

interface Preview { result: FieldType; samples: { title: string; value: Value }[] }

/** 式の入力欄。url を渡すと、保存する前に最近のレコードで計算してみる。 */
export function FormulaInput({ label, value, onChange, fields, url, fieldId, scale, placeholder, onResult, auto }: {
  label: string; value: string; onChange: (v: string) => void; fields: Field[]; url?: string; fieldId?: string; scale?: number; placeholder?: string
  onResult?: (t: FieldType) => void
  auto?: { type: FieldType; label: string; on: string; start?: number } // 自動で入れる式
}) {
  const input = useRef<HTMLTextAreaElement>(null)
  const notify = useRef(onResult)
  useEffect(() => { notify.current = onResult })
  const { type, label: name, on, start } = auto ?? {}
  const [preview, setPreview] = useState<Preview>()
  const [error, setError] = useState('')
  useEffect(() => {
    if (!url || !value.trim()) { setPreview(undefined); setError(''); return }
    let live = true
    const t = setTimeout(() => call<Preview>('POST', url, { fieldId: fieldId ?? '', formula: value, scale, ...(on && { type, label: name, auto: { on, start } }) }).then(
      p => { if (live) { setPreview(p); setError(''); notify.current?.(p.result) } },
      e => { if (live) { setPreview(undefined); setError(message(e)) } }), 400)
    return () => { live = false; clearTimeout(t) }
  }, [url, fieldId, value, scale, type, name, on, start])
  const insert = (text: string) => {
    const el = input.current!
    const [from, to] = [el.selectionStart, el.selectionEnd]
    onChange(value.slice(0, from) + text + value.slice(to))
    requestAnimationFrame(() => { el.focus(); el.setSelectionRange(from + text.length, from + text.length) })
  }
  const shown = preview && ({ id: '', label: '', type: 'formula', required: false, unique: false, options: { result: preview.result } } satisfies Field)
  return (
    <div className="field formula"><span>{label}</span>
      <textarea ref={input} rows={2} aria-label={label} spellCheck={false} placeholder={placeholder} value={value} onChange={e => onChange(e.target.value)} />
      <div className="inserts">{fields.filter(f => usable(f) && f.id !== fieldId).map(f =>
        <button type="button" key={f.id} aria-label={`${f.label}を式に入れる`} onClick={() => insert(`[${f.label.replace(/]/g, ']]')}]`)}>{f.label}</button>)}</div>
      {error && <small className="err" role="alert">{error}</small>}
      {shown && <div className="preview"><small className="muted">{auto ? '入る値の例' : `結果の型: ${typeLabels[preview.result]}`}{preview.samples.length === 0 && '(レコードがないため、計算例はありません)'}</small>
        {preview.samples.length > 0 && <table className="plain"><tbody>{preview.samples.map((s, i) => <tr key={i}><td>{s.title || '(無題)'}</td><td>{s.value === null ? <span className="muted">(空)</span> : <Display field={shown} value={s.value} refs={{}} />}</td></tr>)}</tbody></table>}</div>}
      <details><summary>使える関数</summary><table className="plain"><tbody>{[...(auto ? autoHelp : []), ...help].map(([name, example, text]) =>
        <tr key={name}><th>{name}</th><td>{text}<br /><code>{example}</code></td></tr>)}</tbody></table></details>
    </div>
  )
}
