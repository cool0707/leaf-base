import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { formatNumber, formatText, formatTime, shift } from '../src/format.ts'

const vectors = JSON.parse(readFileSync(new URL('../../internal/service/testdata/formats.json', import.meta.url), 'utf8'))

test('サーバーと同じ結果になる', () => {
  for (const [value, pattern, want] of vectors.number) assert.equal(formatNumber(value, pattern).text, want, `${value} を ${pattern} で`)
  for (const [value, pattern, want] of vectors.time) assert.equal(formatTime(value, pattern).text, want, `${value} を ${pattern} で`)
})
test('色', () => {
  assert.equal(formatNumber('-5', '0;[赤]-0').color, 'red')
  assert.equal(formatNumber('5', '0;[Red]-0').color, undefined)
})
test('文字列', () => {
  assert.equal(formatText('山田', '@" 様"').text, '山田 様')
  assert.equal(formatText('山田', '').text, '山田')
})
test('桁をずらす', () => {
  for (const [v, n, want] of [['10', -2, '0.1'], ['8.25', -2, '0.0825'], ['-150', -2, '-1.5'], ['0.1', 2, '10'], ['1234.50', 0, '1234.5'], ['5', -3, '0.005'], ['0', -2, '0']]) assert.equal(shift(v, n), want)
})
