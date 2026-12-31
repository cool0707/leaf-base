/** 色相(0〜360)・彩度(0〜1)・明るさ(0〜1)。 */
export interface HSV { h: number; s: number; v: number }

export const clamp = (n: number, min: number, max: number) => Math.min(max, Math.max(min, n))

export function toHex({ h, s, v }: HSV): string {
  const part = (n: number) => {
    const k = (n + h / 60) % 6
    return Math.round((v - v * s * clamp(Math.min(k, 4 - k), 0, 1)) * 255).toString(16).padStart(2, '0')
  }
  return '#' + part(5) + part(3) + part(1)
}

export function toHSV(hex: string): HSV {
  const [r = 0, g = 0, b = 0] = [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16) / 255)
  const v = Math.max(r, g, b), d = v - Math.min(r, g, b)
  const h = d === 0 ? 0 : v === r ? (g - b) / d : v === g ? 2 + (b - r) / d : 4 + (r - g) / d
  return { h: (h * 60 + 360) % 360, s: v === 0 ? 0 : d / v, v }
}

/** 入力された色を #rrggbb にそろえる。# の省略、3桁、全角も受け付け、読めなければ undefined。 */
export function parseHex(text: string): string | undefined {
  const m = /^#?([0-9a-f]{3}|[0-9a-f]{6})$/.exec(text.normalize('NFKC').trim().toLowerCase())?.[1]
  return m && '#' + (m.length === 3 ? [...m].map(c => c + c).join('') : m)
}
