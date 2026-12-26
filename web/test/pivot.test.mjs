import assert from 'node:assert/strict'
import test from 'node:test'
import { axisFilters, layout, narrow, periodLabel } from '../src/pivot.ts'

const compare = (_side, _axis, a, b) => (a < b ? -1 : a > b ? 1 : 0)
// 部署 × (年 > 月) の合計。東=30、西=5、空=1
const result = {
  rows: [['西'], ['東'], [null], []], columns: [['2026', '2026-05'], ['2026', '2026-04'], ['2026'], ['2025', '2025-12'], ['2025'], []], total: 4, refs: {},
  cells: [
    { r: 0, c: 1, v: ['5'] }, { r: 0, c: 2, v: ['5'] }, { r: 0, c: 5, v: ['5'] },
    { r: 1, c: 0, v: ['10'] }, { r: 1, c: 1, v: ['20'] }, { r: 1, c: 2, v: ['30'] }, { r: 1, c: 5, v: ['30'] },
    { r: 2, c: 3, v: ['1'] }, { r: 2, c: 4, v: ['1'] }, { r: 2, c: 5, v: ['1'] },
    { r: 3, c: 0, v: ['10'] }, { r: 3, c: 1, v: ['25'] }, { r: 3, c: 2, v: ['35'] }, { r: 3, c: 3, v: ['1'] }, { r: 3, c: 4, v: ['1'] }, { r: 3, c: 5, v: ['36'] },
  ],
}
const config = { rows: [{ field: 'dept' }], columns: [{ field: 'd', unit: 'year' }, { field: 'd', unit: 'month' }], values: [{ field: 'n', fn: 'sum' }] }
const cols = l => l.columns.map(c => c.path.at(-1) ?? '総計')

test('見出しを並べ、小計を後ろに、空と総計を最後に置く', () => {
  const l = layout(result, config, new Set(), compare)
  assert.deepEqual(l.rows.map(r => (r.depth ? r.path[0] : '総計')), ['東', '西', null, '総計'])
  assert.deepEqual(cols(l), ['2025-12', '2025', '2026-04', '2026-05', '2026', '総計'])
  assert.equal(l.cell(l.rows[0], l.columns[2], 0), '20')
  assert.equal(l.cell(l.rows[1], l.columns[3], 0), null)
})
test('列見出しの段組みは、どの段も列の数と合う', () => {
  for (const closed of [[], ['columns["2025"]'], ['columns["2025"]', 'columns["2026"]']]) {
    const l = layout(result, config, new Set(closed), compare)
    const covered = l.bands.map(() => 0)
    l.bands.forEach((band, i) => band.forEach(b => { for (let k = 0; k < b.rows; k++) covered[i + k] += b.span }))
    assert.deepEqual(covered, l.bands.map(() => l.columns.length), closed.join())
  }
  const l = layout(result, config, new Set(['columns["2025"]']), compare)
  assert.deepEqual(cols(l), ['2025', '2026-04', '2026-05', '2026', '総計'])
  assert.deepEqual(l.bands[0].map(b => [b.head.path.at(-1), b.span, b.rows, b.label]), [['2025', 1, 2, 'value'], ['2026', 3, 1, 'value'], [undefined, 1, 2, 'total']])
  assert.deepEqual(l.bands[1].map(b => [b.head.path.at(-1), b.label]), [['2026-04', 'value'], ['2026-05', 'value'], ['2026', 'subtotal']])
})
test('値の大きい順、割合、色分け', () => {
  const l = layout(result, { ...config, order: 'desc', show: 'row', heat: true }, new Set(), compare)
  assert.deepEqual(l.rows.map(r => r.path[0] ?? (r.depth ? null : '総計')), ['東', '西', null, '総計'])
  const total = l.columns.at(-1), april = l.columns[2]
  assert.equal(l.ratio(l.rows[0], total, 0), 1)
  assert.equal(l.ratio(l.rows[0], april, 0), 20 / 30)
  assert.equal(l.ratio(l.rows[2], april, 0), null)
  assert.equal(l.heat(l.rows[1], april, 0), 1)
  assert.equal(l.heat(l.rows[0], total, 0), 0)
  assert.equal(layout(result, { ...config, show: 'total', values: [{ field: 'n', fn: 'avg' }] }, new Set(), compare).ratio(l.rows[0], april, 0), undefined)
})
test('行も列もなければ総計だけになる', () => {
  const l = layout({ rows: [[]], columns: [[]], cells: [{ r: 0, c: 0, v: ['4'] }], total: 4, refs: {} }, { rows: [], columns: [], values: null }, new Set(), compare)
  assert.deepEqual([l.rows.length, l.columns.length, l.bands.length, l.cell(l.rows[0], l.columns[0], 0)], [1, 1, 0, '4'])
})
test('見出しから明細の条件を作る', () => {
  const date = { id: 'd', type: 'date', options: {} }, num = { id: 'n', type: 'decimal', options: { scale: 1 } }
  const range = (unit, v) => axisFilters({ field: 'd', unit }, date, v).map(f => f.op + f.value).join(' ')
  assert.equal(range('fiscal', '2026'), 'gte2026-04-01 lt2027-04-01')
  assert.equal(range('quarter', '2026-Q4'), 'gte2026-10-01 lt2027-01-01')
  assert.equal(range('month', '2026-12'), 'gte2026-12-01 lt2027-01-01')
  assert.equal(range('week', '2026-12-28'), 'gte2026-12-28 lt2027-01-04')
  assert.deepEqual(axisFilters({ field: 'd', unit: 'month' }, date, null), [{ field: 'd', op: 'empty' }])
  assert.deepEqual(axisFilters({ field: 'n', step: '0.5' }, num, '1.5'), [{ field: 'n', op: 'gte', value: '1.5' }, { field: 'n', op: 'lt', value: '2.0' }])
  assert.deepEqual(axisFilters({ field: 'b' }, { id: 'b', type: 'boolean', options: {} }, false), [{ field: 'b', op: 'eq', value: false }])
  assert.equal(periodLabel('quarter', '2026-Q2'), '2026年4〜6月')
  assert.equal(periodLabel('month', '2026-04'), '2026年4月')
})
test('年度と四半期のような重なる範囲は、狭いほうだけを残す', () => {
  const f = (field, op, value) => ({ field, op, value })
  assert.deepEqual(narrow([f('d', 'gte', '2025-04-01'), f('d', 'lt', '2026-04-01'), f('d', 'gte', '2026-01-01'), f('d', 'lt', '2026-04-01'), f('s', 'eq', 'x')], () => false), [f('d', 'gte', '2026-01-01'), f('d', 'lt', '2026-04-01'), f('s', 'eq', 'x')])
  assert.deepEqual(narrow([f('n', 'gte', '100'), f('n', 'lt', '200'), f('n', 'gte', '90'), f('n', 'lt', '110')], () => true), [f('n', 'gte', '100'), f('n', 'lt', '110')])
})
