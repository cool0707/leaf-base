import type { Field, FieldType } from './api'

/** 連番の数え方。画面で選んだ内容と式を、相互に変換する。 */
export interface Sequence {
  period: Period
  first: number // 年度の始まりの月
  date: string // 期間を決める日付の項目名。空なら操作した日
  by: string[] // 同じ値ごとに数える項目の名前
  show: boolean // 範囲を番号の前に付ける
  prefix: string
  digits: number
}
export type Period = '' | 'year' | 'fiscal' | 'month' | 'day'

const periods: Record<Exclude<Period, ''>, (date: string, first: number) => { key: string; text: string }> = {
  year: d => ({ key: `YEAR(${d})`, text: `TEXT(${d}, "yyyy")` }),
  fiscal: (d, first) => { const key = first === 4 ? `FISCALYEAR(${d})` : `FISCALYEAR(${d}, ${first})`; return { key, text: key } },
  month: d => ({ key: `TEXT(${d}, "yyyymm")`, text: `TEXT(${d}, "yyyymm")` }),
  day: d => ({ key: `TEXT(${d}, "yyyymmdd")`, text: `TEXT(${d}, "yyyymmdd")` }),
}
const name = (label: string) => `[${label.replace(/]/g, ']]')}]`
const hidden: FieldType[] = ['user', 'relation', 'multiselect', 'boolean']

/** 同じ値ごとに数えられる項目 */
export const groupable = (f: Field) => !['longtext', 'date', 'datetime', 'decimal'].includes(f.type)
/** 番号の前に付けられる項目。ユーザーと参照は式で文字列にできない。 */
export const showable = (f: Field) => groupable(f) && !hidden.includes(f.type)

export function buildSequence(s: Sequence, type: FieldType, fields: Field[]): string {
  const period = s.period && periods[s.period](s.date ? name(s.date) : 'TODAY()', s.first)
  const seq = `SEQ(${[...s.by.map(name), ...(period ? [period.key] : [])].join(', ')})`
  if (type === 'integer') return seq
  const shown = s.show ? [...s.by.filter(l => fields.some(f => f.label === l && showable(f))).map(name), ...(period ? [period.text] : [])] : []
  return [...(s.prefix ? [`"${s.prefix.replace(/"/g, '""')}"`] : []), ...shown.flatMap(x => [x, '"-"']), `TEXT(${seq}, "${'0'.repeat(s.digits)}")`].join(' & ')
}

/** 文字列と項目名の外にある空白を除く */
const squeeze = (src: string) => src.replace(/"(?:[^"]|"")*"|\[(?:[^\]]|\]\])*\]|\s+/g, x => (/^\s/.test(x) ? '' : x))

/** 式を画面の選択に戻す。画面で作れる形でなければ undefined。 */
export function parseSequence(src: string, type: FieldType, fields: Field[]): Sequence | undefined {
  const m = (type === 'integer' ? /^()SEQ\((.*)\)()$/ : /^(?:"((?:[^"]|"")*)"&)?.*?TEXT\(SEQ\((.*)\),"(0+)"\)$/).exec(squeeze(src))
  if (!m) return
  const s: Sequence = { period: '', first: 4, date: '', by: [], show: false, prefix: (m[1] ?? '').replace(/""/g, '"'), digits: m[3]!.length || 4 }
  const label = (x: string) => x.slice(1, -1).replace(/\]\]/g, ']')
  for (const [all, fn, date, arg] of m[2]!.matchAll(/(YEAR|FISCALYEAR|TEXT)\((TODAY\(\)|\[(?:[^\]]|\]\])*\])(?:,(\d+|"[a-z]+"))?\)|\[(?:[^\]]|\]\])*\]/g)) {
    if (!fn) { s.by.push(label(all)); continue }
    s.period = fn === 'YEAR' ? 'year' : fn === 'FISCALYEAR' ? 'fiscal' : arg === '"yyyymm"' ? 'month' : 'day'
    s.date = date === 'TODAY()' ? '' : label(date!)
    if (fn === 'FISCALYEAR' && arg) s.first = Number(arg)
  }
  if (!s.by.every(l => fields.some(f => f.label === l && groupable(f))) || (s.date && !fields.some(f => f.label === s.date && (f.type === 'date' || f.type === 'datetime')))) return
  // 組み立て直して同じ式になるものだけを、画面で扱えるとみなす
  return [s, { ...s, show: true }].find(x => squeeze(buildSequence(x, type, fields)) === squeeze(src))
}
