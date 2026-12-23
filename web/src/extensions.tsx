// 将来のプラグインのための拡張ポイント。本体の機能もここを通して呼び出し、常に動く状態を保つ。
import { Fragment, type ReactNode } from 'react'
import type { Obj, Rec, Values } from './api'

interface Events {
  /** 一覧を表示したとき */
  'list.show': { appId: string; object: Obj }
  /** 詳細・編集フォームを開いたとき。record が無ければ新規作成 */
  'record.show': { appId: string; object: Obj; record?: Rec }
  /** フォームで値を変えたとき。values を書き換えると他の項目に反映される */
  'record.change': { appId: string; object: Obj; fieldId: string; values: Values }
  /** 保存の直前。errors に「フィールドID: 理由」を入れると保存を中止する */
  'record.beforeSave': { appId: string; object: Obj; record?: Rec; values: Values; errors: Record<string, string> }
  'record.afterSave': { appId: string; object: Obj; recordId: string }
}
type Handler<K extends keyof Events> = (e: Events[K]) => void | Promise<void>

const handlers = new Map<keyof Events, Set<Handler<never>>>()

export function subscribe<K extends keyof Events>(name: K, fn: Handler<K>) {
  const set = handlers.get(name) ?? new Set()
  handlers.set(name, set.add(fn as Handler<never>))
  return () => { set.delete(fn as Handler<never>) }
}

export async function publish<K extends keyof Events>(name: K, event: Events[K]) {
  for (const fn of handlers.get(name) ?? []) await (fn as Handler<K>)(event)
  return event
}

interface Slots {
  'list.actions': { appId: string; object: Obj }
  'record.actions': { appId: string; object: Obj; record: Rec }
}
const slots = new Map<keyof Slots, ((p: never) => ReactNode)[]>()

export function fillSlot<K extends keyof Slots>(name: K, render: (p: Slots[K]) => ReactNode) {
  slots.set(name, [...(slots.get(name) ?? []), render as (p: never) => ReactNode])
}

export function Slot<K extends keyof Slots>({ name, ctx }: { name: K; ctx: Slots[K] }) {
  return <>{(slots.get(name) ?? []).map((r, i) => <Fragment key={i}>{(r as (p: Slots[K]) => ReactNode)(ctx)}</Fragment>)}</>
}

export interface RecordTab { id: string; label: string; render: (p: { appId: string; object: Obj; record: Rec }) => ReactNode }
export const recordTabs: RecordTab[] = []
