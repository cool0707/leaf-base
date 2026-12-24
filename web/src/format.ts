// 表示形式。Excel の書式記号のうち、よく使うものを解釈する。
// 数式の TEXT 関数は internal/service/format.go にある同じ実装を使う。両者は testdata/formats.json で同じ結果になることを確かめる。

export interface Formatted { text: string; color?: string }
interface Token { text: string; literal: boolean }
interface Section { tokens: Token[]; color?: string }

const colors: Record<string, string> = {
  赤: 'red', red: 'red', 青: 'blue', blue: 'blue', 緑: 'green', green: 'green', 黒: 'black', black: 'black',
  黄: 'yellow', yellow: 'yellow', 紫: 'magenta', magenta: 'magenta', 水: 'cyan', cyan: 'cyan', 白: 'white', white: 'white',
}

function split(pattern: string): Section[] {
  const out: Section[] = [{ tokens: [] }]
  const cs = [...pattern]
  const add = (text: string, literal: boolean) => out[out.length - 1]!.tokens.push({ text, literal })
  for (let i = 0; i < cs.length; i++) {
    const until = (end: string) => { let s = ''; for (i++; i < cs.length && cs[i] !== end; i++) s += cs[i]; return s }
    const c = cs[i]!
    if (c === ';') out.push({ tokens: [] })
    else if (c === '"') add(until('"'), true)
    else if (c === '[') {
      const s = until(']')
      if (s.startsWith('$')) add(s.slice(1).split('-')[0]!, true) // [$¥-411]
      else if (colors[s.toLowerCase()]) out[out.length - 1]!.color = colors[s.toLowerCase()]
    } else if (c === '\\' || c === '_' || c === '*') {
      i++
      if (c === '\\' && i < cs.length) add(cs[i]!, true)
      else if (c === '_') add(' ', true)
    } else add(c, false)
  }
  return out
}

const isGeneral = (p: string) => p === '' || p === 'G/標準' || p === '標準' || p.toLowerCase() === 'general'
const pow10 = (n: number) => 10n ** BigInt(n)

/** 10進の文字列を 10 の n 乗倍する。桁落ちを避けるため、数値には直さない。 */
export function shift(value: string, n: number): string {
  const [, sign = '', whole = '', frac = ''] = /^(-?)(\d*)\.?(\d*)$/.exec(value) ?? []
  const digits = '0'.repeat(Math.max(0, -n)) + whole + frac + '0'.repeat(Math.max(0, n))
  const at = Math.max(0, -n) + whole.length + n
  const tail = digits.slice(at).replace(/0+$/, '')
  return sign + (digits.slice(0, at).replace(/^0+/, '') || '0') + (tail && '.' + tail)
}

/** value は "-1234.50" のような10進の文字列。 */
export function formatNumber(value: string, pattern: string): Formatted {
  if (isGeneral(pattern)) return { text: shift(value, 0) }
  const negative = value.startsWith('-')
  const [whole10 = '', frac10 = ''] = value.replace('-', '').split('.')
  let n = BigInt(whole10 + frac10 || '0')
  let scale = frac10.length
  const sections = split(pattern)
  const section = n > 0n && negative && sections.length > 1 ? sections[1]! : n === 0n && sections.length > 2 ? sections[2]! : sections[0]!
  let sign = negative && sections.length === 1 ? '-' : ''
  const tokens = section.tokens
  const isDigit = (t: Token) => !t.literal && '0#?'.includes(t.text)
  let point = tokens.length, last = -1, whole = 0, frac = 0, grouped = false
  tokens.forEach((t, i) => {
    if (isDigit(t)) { if (i > point) frac++; else { whole++; last = i } }
    else if (!t.literal && t.text === '.' && point === tokens.length) point = i
    else if (!t.literal && t.text === '%') n *= 100n
  })
  tokens.forEach((t, i) => { // 数字の間のコンマは桁区切り、最後の数字の後のコンマは千単位の省略
    if (!t.literal && t.text === ',' && i < point && whole > 0) { if (i < last) grouped = true; else scale += 3 }
  })
  n = scale > frac ? (n * 2n + pow10(scale - frac)) / (2n * pow10(scale - frac)) : n * pow10(frac - scale)
  if (n === 0n) sign = ''
  const all = String(n).padStart(frac + 1, '0')
  let digits = all.slice(0, all.length - frac).replace(/^0+/, '')
  const decimals = all.slice(all.length - frac)

  // 整数部は右から埋め、いちばん左の記号に残りをすべて入れる
  const put: string[] = tokens.map(() => '')
  for (let i = Math.min(point, tokens.length) - 1, pos = 0, left = whole; i >= 0; i--) {
    if (!isDigit(tokens[i]!)) continue
    left--
    do {
      let d = { '0': '0', '#': '', '?': ' ' }[tokens[i]!.text]!
      if (digits) { d = digits.slice(-1); digits = digits.slice(0, -1) }
      if (grouped && pos > 0 && pos % 3 === 0 && d.trim()) d += ','
      put[i] = d + put[i]
      pos++
    } while (left === 0 && digits)
  }
  let keep = 0 // 小数部で表示する桁数
  for (let i = point + 1, k = 0; i < tokens.length; i++) {
    if (isDigit(tokens[i]!) && (k++, tokens[i]!.text === '0' || /[1-9]/.test(decimals.slice(k - 1)))) keep = k
  }
  let text = sign, k = 0
  tokens.forEach((t, i) => {
    if (t.literal) text += t.text
    else if (isDigit(t)) text += i < point ? put[i] : k++ < keep ? decimals[k - 1] : ''
    else if (i === point) text += (whole === 0 ? digits : '') + (keep > 0 ? '.' : '')
    else if (t.text !== ',' || whole === 0) text += t.text
  })
  return { text, color: section.color }
}

const eras = [['2019-05-01', '令和', 'R'], ['1989-01-08', '平成', 'H'], ['1926-12-25', '昭和', 'S'], ['1912-07-30', '大正', 'T'], ['1868-01-25', '明治', 'M']] as const
const weekdays = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']

/** value は YYYY-MM-DD か、時刻帯のない YYYY-MM-DDTHH:MM:SS。 */
export function formatTime(value: string, pattern: string): Formatted {
  const [y = 0, mo = 0, d = 0, h = 0, mi = 0, s = 0] = value.split(/\D/).map(Number)
  const week = new Date(value.slice(0, 10) + 'T00:00:00Z').getUTCDay()
  const { tokens, color } = split(pattern)[0]!
  const parts: { text: string; code: string }[] = []
  let half = false
  for (let i = 0; i < tokens.length; i++) {
    const t = tokens[i]!
    if (t.literal) { parts.push({ text: t.text, code: '' }); continue }
    if (/^am\/pm$/i.test(tokens.slice(i, i + 5).map(x => (x.literal ? '\0' : x.text)).join(''))) { parts.push({ text: '', code: 'p' }); half = true; i += 4; continue }
    const c = t.text.toLowerCase()
    if (!'yemdahsg'.includes(c)) { parts.push({ text: t.text, code: '' }); continue }
    let n = 1
    for (; tokens[i + 1] && !tokens[i + 1]!.literal && tokens[i + 1]!.text.toLowerCase() === c; i++) n++
    parts.push({ text: c.repeat(n), code: c })
  }
  const near = (i: number, step: number) => { for (let j = i + step; parts[j]; j += step) if (parts[j]!.code) return parts[j]!.code; return '' }
  const era = eras.find(e => value.slice(0, 10) >= e[0])
  const two = (n: number, width: number) => String(n).padStart(Math.min(width, 2), '0')
  const text = parts.map((p, i) => {
    const n = p.text.length
    switch (p.code) {
      case 'y': return n <= 2 ? two(y % 100, 2) : String(y).padStart(4, '0')
      case 'e': return two(era ? y - Number(era[0].slice(0, 4)) + 1 : y, n)
      case 'g': return !era ? '' : n >= 3 ? era[1] : n === 2 ? era[1][0]! : era[2]
      case 'm': return two(near(i, -1) === 'h' || near(i, 1) === 's' ? mi : mo, n)
      case 'd': return n >= 4 ? weekdays[week]! : n === 3 ? weekdays[week]!.slice(0, 3) : two(d, n)
      case 'a': return '日月火水木金土'[week]! + (n >= 4 ? '曜日' : '')
      case 'h': return two(half ? ((h + 11) % 12) + 1 : h, n)
      case 's': return two(s, n)
      case 'p': return h < 12 ? 'AM' : 'PM'
      default: return p.text
    }
  }).join('')
  return { text, color }
}

/** 文字列の書式。@ を値に置き換える。 */
export function formatText(value: string, pattern: string): Formatted {
  const { tokens, color } = split(pattern)[0]!
  if (isGeneral(pattern) || !tokens.some(t => !t.literal && t.text === '@')) return { text: value, color }
  return { text: tokens.map(t => (!t.literal && t.text === '@' ? value : t.text)).join(''), color }
}

const pad = (n: number, width = 2) => String(n).padStart(width, '0')
/** 日時(ISO 8601)を、ブラウザーの時刻帯での YYYY-MM-DDTHH:MM:SS にする。 */
export function localTime(iso: string): string {
  const d = new Date(iso)
  return `${pad(d.getFullYear(), 4)}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}
