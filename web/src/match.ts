// 検索で一致した部分を示すための文字の比較。サーバーの fold と同じく、全角と半角、大文字と小文字、ひらがなとカタカナを区別しない。

export const fold = (s: string) => s.normalize('NFKC').replace(/[ァ-ヶ]/g, c => String.fromCharCode(c.charCodeAt(0) - 0x60)).toLowerCase()
export const words = (search: string) => fold(search).split(/\s+/).filter(Boolean).slice(0, 10)

/** 文字列を、語に一致する部分とそうでない部分に分ける。 */
export function split(text: string, terms: string[]): { text: string; hit: boolean }[] {
  if (!terms.length || !text) return [{ text, hit: false }]
  // 1文字がそろえた後に複数の文字になること(㈱ など)があるので、元の位置を覚えておく
  let folded = ''
  const from: number[] = [], to: number[] = []
  let at = 0
  for (const { segment } of new Intl.Segmenter('ja', { granularity: 'grapheme' }).segment(text)) {
    const f = fold(segment)
    for (let i = 0; i < f.length; i++) { from.push(at); to.push(at + segment.length) }
    folded += f
    at += segment.length
  }
  const hit = new Array<boolean>(text.length).fill(false)
  for (const w of terms) {
    for (let i = folded.indexOf(w); i >= 0; i = folded.indexOf(w, i + w.length)) hit.fill(true, from[i], to[i + w.length - 1])
  }
  const out: { text: string; hit: boolean }[] = []
  for (let i = 0; i < text.length;) {
    let j = i
    while (j < text.length && hit[j] === hit[i]) j++
    out.push({ text: text.slice(i, j), hit: hit[i]! })
    i = j
  }
  return out
}
