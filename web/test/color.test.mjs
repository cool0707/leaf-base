import assert from 'node:assert/strict'
import test from 'node:test'
import { parseHex, toHex, toHSV } from '../src/color.ts'

test('色を変換して戻しても変わらない', () => {
  for (let n = 0; n < 0x1000000; n += 4099) {
    const hex = '#' + n.toString(16).padStart(6, '0')
    assert.equal(toHex(toHSV(hex)), hex)
  }
  assert.equal(toHex(toHSV('#ffffff')), '#ffffff')
})

test('色相・彩度・明るさから色を作る', () => {
  assert.equal(toHex({ h: 0, s: 1, v: 1 }), '#ff0000')
  assert.equal(toHex({ h: 120, s: 1, v: 1 }), '#00ff00')
  assert.equal(toHex({ h: 240, s: 1, v: 1 }), '#0000ff')
  assert.equal(toHex({ h: 360, s: 1, v: 1 }), '#ff0000')
  assert.equal(toHex({ h: 200, s: 0, v: 0 }), '#000000')
})

test('16進数の入力を読む', () => {
  for (const s of ['#1D63B8', '1d63b8', ' #1d63b8 ', '＃１ｄ６３ｂ８']) assert.equal(parseHex(s), '#1d63b8')
  assert.equal(parseHex('#abc'), '#aabbcc')
  for (const s of ['', '#', '#12', '#12345', '#12345g', 'red']) assert.equal(parseHex(s), undefined)
})
