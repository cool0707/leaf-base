// 一覧の表示方法(表・カード・WBS・ピボット)に共通する型と部品。
import { useEffect, useState } from 'react'
import { get, type AppInfo, type Branch, type Field, type Filter, type Obj, type Rec, type RecPage, type Schema, type Values } from './api'
import type { Look } from './view'

/** 表示方法ごとの画面に渡すもの。 */
export interface ListProps {
  app: AppInfo; object: Obj; schema: Schema; branch?: Branch
  look: Look; patch: (c: Partial<Look>) => void
  search: string; editable: boolean; recordId?: string
  open: (id?: string) => void
  /** 1件を保存する。失敗は画面に知らせたうえで undefined を返す */
  save: (rec: Rec, values: Values) => Promise<RecPage | 'stale' | undefined>
  /** データが変わるたびに増える。読み込みの依存に入れて、読み直すきっかけにする */
  revision: number
  /** 今の条件で API を呼ぶときの URL。extra は追加の引数 */
  url: (path: string, extra?: Record<string, string>, filters?: Filter[]) => string
  /** 読み込んだ件数と参照先の見出しを、一覧の側に知らせる */
  loaded: (total: number, refs: Record<string, string>) => void
}

/** 要素の幅を追う。 */
export function useWidth() {
  const [el, ref] = useState<HTMLElement | null>(null)
  const [width, setWidth] = useState(0)
  useEffect(() => {
    if (!el) return
    const watch = new ResizeObserver(() => setWidth(el.clientWidth))
    watch.observe(el)
    setWidth(el.clientWidth)
    return () => watch.disconnect()
  }, [el])
  return [ref, width, el] as const
}

/** 条件に使われている参照先のうち、見出しが分からないものを取りに行く。 */
export function useFilterRefs(appId: string, object: Obj, filters: Filter[], known: Record<string, string>) {
  const [found, setFound] = useState<Record<string, string>>({})
  const missing = filters.flatMap(f => {
    const target = object.fields.find(x => x.id === f.field)?.options.targetObjectId
    if (!target) return []
    return (Array.isArray(f.value) ? f.value.slice(0, 3) : [f.value]).flatMap(v => (typeof v === 'string' && v && !(v in known) && !(v in found) ? [target + '/' + v] : []))
  }).join()
  useEffect(() => {
    let live = true
    for (const key of missing.split(',').filter(Boolean)) {
      const [target, id] = key.split('/')
      get<RecPage>(`/apps/${appId}/objects/${target}/records/${id}`).then(p => p.records[0]!.title || '(無題)', () => '(削除されたレコード)')
        .then(title => { if (live) setFound(f => ({ ...f, [id!]: title })) })
    }
    return () => { live = false }
  }, [appId, missing])
  return { ...found, ...known }
}

/** 列の幅の既定値。 */
export function defaultWidth(f: Field, type: Field['type']): number {
  const base = { text: 190, longtext: 260, integer: 110, decimal: 120, boolean: 80, date: 116, datetime: 156, select: 120, multiselect: 190, user: 130, relation: 180, formula: 140 }[type]
  return Math.min(320, Math.max(base, f.label.length * 14 + 48))
}

export async function copyText(text: string) {
  if (navigator.clipboard && isSecureContext) return navigator.clipboard.writeText(text)
  const area = document.createElement('textarea') // HTTP で開いているときは clipboard が使えない
  area.value = text
  area.style.cssText = 'position:fixed;opacity:0'
  document.body.append(area)
  area.select()
  const ok = document.execCommand('copy')
  area.remove()
  if (!ok) throw new Error('コピーできませんでした')
}
