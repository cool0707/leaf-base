// アプリごとのキーカラー。保存するのは1色だけで、ボタンや背景などの色は styles.css が --key から作る。
import { useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react'
import { ColorPanel } from './ColorPanel'
import { Popover } from './ui'

export const standard = '#2f7d4f'
const presets = [['緑(標準)', ''], ['青緑', '#0f766e'], ['青', '#1d63b8'], ['紺', '#2a4374'], ['紫', '#6b46b5'], ['ピンク', '#b0306e'], ['赤', '#b3322b'], ['オレンジ', '#a94c08'], ['茶', '#7a5230'], ['灰', '#4f5b66']] as const

const slot = (appId: string) => `leaf.color.${appId.split('@')[0]}`

/** 画面全体をアプリの色にする。色を読み込むまでは、前に開いたときの色を使ってちらつきを防ぐ。 */
export function useKeyColor(appId: string, color?: string, preview?: string) {
  const now = preview ?? color ?? sessionStorage.getItem(slot(appId)) ?? ''
  useLayoutEffect(() => { if (color !== undefined) sessionStorage.setItem(slot(appId), color) }, [appId, color])
  useLayoutEffect(() => {
    const root = document.documentElement
    if (!now) return
    root.style.setProperty('--key', now)
    root.dataset.key = ''
    return () => { root.style.removeProperty('--key'); delete root.dataset.key }
  }, [now])
}

type Preset = readonly [name: string, color: string]
/** 丸いアイコンの背景色。標準は白で、キーカラーと違って緑も1色として選ぶ。 */
export const avatarPresets: readonly Preset[] = [['白(標準)', ''], ['緑', standard], ...presets.slice(1)]

export function ColorPicker({ value, onChange, legend = 'キーカラー', presets: list = presets, base = standard }: { value: string; onChange: (v: string) => void; legend?: string; presets?: readonly Preset[]; base?: string }) {
  const [open, setOpen] = useState(false)
  const button = useRef<HTMLButtonElement>(null)
  const custom = !list.some(([, c]) => c === value)
  return <fieldset className="colors"><legend>{legend}</legend>
    <div className="row">
      {list.map(([name, c]) => <label key={name} title={name}><input type="radio" name="key-color" aria-label={name} checked={c === value} onChange={() => onChange(c)} style={{ background: c || base }} /></label>)}
      <button ref={button} type="button" className={'custom' + (custom ? ' on' : '')} aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(!open)}><span className="swatch" style={custom ? { background: value } : undefined} />ほかの色</button>
    </div>
    {open && button.current && <Popover anchor={button.current} label="ほかの色" onClose={() => setOpen(false)}><ColorPanel value={value || base} onChange={onChange} /></Popover>}
    <small className="muted">明るい色を選んでも、文字が読めるように濃くして使います</small>
  </fieldset>
}

// 画面の明るさ。端末ごとの好みなので、サーバーではなくブラウザーに保存する。
export const schemes = [['', '端末の設定に合わせる'], ['light', 'ライト'], ['dark', 'ダーク']] as const
type Scheme = (typeof schemes)[number][0]
const schemeKey = 'leaf.scheme'
const readScheme = (): Scheme => { const v = localStorage.getItem(schemeKey); return v === 'light' || v === 'dark' ? v : '' }
const applyScheme = () => { document.documentElement.style.colorScheme = readScheme() }
const watchers = new Set<() => void>()
const changed = () => { applyScheme(); watchers.forEach(f => f()) }
applyScheme()
addEventListener('storage', e => { if (e.key === schemeKey || e.key === null) changed() }) // ほかのタブでの変更

export const saveScheme = (v: Scheme) => { if (v) localStorage.setItem(schemeKey, v); else localStorage.removeItem(schemeKey); changed() }
export const useScheme = () => useSyncExternalStore(f => { watchers.add(f); return () => { watchers.delete(f) } }, readScheme)
