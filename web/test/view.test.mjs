import assert from 'node:assert/strict'
import test from 'node:test'
import { fold, split, words } from '../src/match.ts'
import { moveColumn, sameLook, shownFields, tidy, toggleSort } from '../src/view.ts'

const f = (id, type = 'text') => ({ id, label: id, type, options: {} })
const object = { id: 'o', fields: [f('a'), f('b'), f('c'), f('d')], views: [] }
const look = c => tidy(object, c)
const ids = l => shownFields(object, l).map(x => x.id).join('')

test('検索語に一致する部分を、かな・全角・大文字の違いを無視して分ける', () => {
  assert.equal(fold('ＡＢＣ　サーバー ㈱'), 'abc さーばー (株)')
  assert.deepEqual(words(' サーバ　ABC '), ['さーば', 'abc'])
  const hits = (text, q) => split(text, words(q)).filter(p => p.hit).map(p => p.text)
  assert.deepEqual(hits('第1サーバー室のサーバ', 'さーば'), ['サーバ', 'サーバ'])
  assert.deepEqual(hits('㈱リーフ', '株'), ['㈱'])
  assert.deepEqual(hits('ガス', 'がす'), ['ガス']) // 濁点が分かれた文字
  assert.deepEqual(hits('ABCD', 'ab bc'), ['ABC'])
  assert.deepEqual(split('そのまま', []), [{ text: 'そのまま', hit: false }])
  assert.equal(split('👨‍👩‍👧のabc', ['abc']).map(p => p.text).join(''), '👨‍👩‍👧のabc')
})
test('設定をそろえる', () => {
  assert.deepEqual(look({ columns: ['a', 'b', 'c', 'd'] }).columns, []) // 全部を元の順で出すのは、標準と同じ
  assert.deepEqual(look({ columns: ['d', 'x', 'a'], pinned: ['x', 'a'], widths: { x: 100, b: 90 }, sort: [{ field: 'x' }, { field: 'b' }], filters: [{ field: 'x', op: 'empty' }] }),
    { columns: ['d', 'a'], pinned: ['a'], widths: { b: 90 }, sort: [{ field: 'b' }], filters: [] })
  assert.equal(look({ card: { group: 'x' } }).card, undefined)
  assert.deepEqual(look({ wbs: { start: 'a', end: 'x', line: false, scale: 'day' } }).wbs, { scale: 'day', start: 'a' })
  assert.deepEqual(look({ pivot: { rows: null, columns: [{ field: 'x' }], values: null } }).pivot, undefined)
})
test('違いは、書いた順によらず見つける', () => {
  assert.ok(sameLook(look({ widths: { a: 90, b: 80 } }), look({ widths: { b: 80, a: 90 } })))
  assert.ok(!sameLook(look({ widths: { a: 90 } }), look({ widths: { a: 91 } })))
  assert.ok(!sameLook(look({ columns: ['a', 'b'] }), look({ columns: ['b', 'a'] })))
  assert.ok(sameLook(look({ filters: [{ op: 'eq', field: 'a', value: '1' }] }), look({ filters: [{ field: 'a', op: 'eq', value: '1' }] })))
})
test('列の並び', () => {
  assert.equal(ids(look({ pinned: ['c'] })), 'cabd')
  const move = (l, ...args) => ids(look({ ...l, ...moveColumn(object, l, ...args) }))
  assert.equal(move(look({}), 'd', 'b', false), 'adbc')
  assert.equal(move(look({}), 'a', 'c', true), 'bcad')
  assert.deepEqual(moveColumn(object, look({ pinned: ['a'] }), 'c', 'a', false).pinned, ['c', 'a'])
  assert.deepEqual(moveColumn(object, look({ pinned: ['a', 'b'] }), 'a', 'd', true).pinned, ['b'])
})
test('並べ替えの切り替え', () => {
  const a = { field: 'a' }, ad = { field: 'a', desc: true }, b = { field: 'b' }
  assert.deepEqual([[], [a], [ad]].map(s => toggleSort(s, 'a', false)), [[a], [ad], []])
  assert.deepEqual(toggleSort([b], 'a', false), [a])
  assert.deepEqual(toggleSort([b], 'a', true), [b, a])
  assert.deepEqual(toggleSort([a, b], 'a', true), [ad, b])
  assert.deepEqual(toggleSort([ad, b], 'a', true), [b])
})
