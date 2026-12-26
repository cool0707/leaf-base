// アプリごとのキーカラー。保存するのは1色だけで、ボタンや背景などの色は styles.css が --key から作る。
import { useLayoutEffect } from 'react'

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

export function ColorPicker({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const custom = !presets.some(([, c]) => c === value)
  return <fieldset className="colors"><legend>キーカラー</legend>
    <div className="row">
      {presets.map(([name, c]) => <label key={name} title={name}><input type="radio" name="key-color" aria-label={name} checked={c === value} onChange={() => onChange(c)} style={{ background: c || standard }} /></label>)}
      <label className={'custom' + (custom ? ' on' : '')}><input type="color" aria-label="ほかの色" value={value || standard} onChange={e => onChange(e.target.value)} />ほかの色</label>
    </div>
    <small className="muted">明るい色を選んでも、文字が読めるように濃くして使います</small>
  </fieldset>
}
