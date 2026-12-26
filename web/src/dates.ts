// 日付だけの計算。時刻帯の影響を受けないよう、1970-01-01 からの日数で扱う。

const DAY = 86400000
export const toDay = (date: string) => Math.round(Date.parse(date.slice(0, 10) + 'T00:00:00Z') / DAY)
export const fromDay = (n: number) => new Date(n * DAY).toISOString().slice(0, 10)
/** 0 が日曜日。 */
export const weekday = (n: number) => (((n + 4) % 7) + 7) % 7
export const parts = (n: number) => { const [y, m, d] = fromDay(n).split('-').map(Number); return { y: y!, m: m!, d: d! } }
/** その月の1日。months だけ後の月にする。 */
export const monthStart = (n: number, months = 0) => { const { y, m } = parts(n); return Math.round(Date.UTC(y, m - 1 + months, 1) / DAY) }
/** その日の0時(ブラウザーの時刻帯)を ISO 8601 にする。 */
export const localMidnight = (date: string) => new Date(date + 'T00:00:00').toISOString()
