import assert from 'node:assert/strict'
import test from 'node:test'
import { fromDay, monthStart, toDay, weekday } from '../src/dates.ts'
import { average, build, flatten, isRatio, late, leaves, linePoint, planned, range, ticks } from '../src/wbs.ts'

const day = v => (v ? toDay(v) : null)
const rec = (id, start, end, progress, parent, extra) => ({ id, values: { s: start, e: end, p: progress, parent, ...extra } })
const c = { start: 's', end: 'e', progress: 'p', tree: 'parent' }
const read = { day, ratio: false }

test('日付の計算', () => {
  assert.equal(fromDay(toDay('2024-02-29') + 1), '2024-03-01')
  assert.equal(weekday(toDay('2026-04-05')), 0)
  assert.equal(weekday(toDay('1969-12-28')), 0)
  assert.equal(fromDay(monthStart(toDay('2026-11-15'), 3)), '2027-02-01')
})
test('階層に番号を付け、日付と進捗を上にまとめる', () => {
  const [root, other] = build([
    rec('a', null, null, null), rec('b', '2026-04-01', '2026-04-10', 100, 'a'), rec('c', '2026-04-11', '2026-04-20', 0, 'a'), rec('d', '2026-05-01', null, 30),
  ], c, 'parent', read)
  assert.deepEqual([root.no, root.children.map(n => n.no), other.no], ['1', ['1.1', '1.2'], '2'])
  assert.deepEqual([fromDay(root.start), fromDay(root.end), root.progress, root.rolled], ['2026-04-01', '2026-04-20', 0.5, true])
  assert.equal(other.end, other.start) // 片方だけなら1日の作業
  assert.deepEqual(flatten([root, other], new Set(['a'])).map(n => n.id), ['a', 'd'])
  assert.deepEqual(leaves([root, other]).map(n => n.id), ['b', 'c', 'd'])
})
test('親が循環しても、すべての作業が1回ずつ出る', () => {
  const list = build([rec('a', null, null, null, 'b'), rec('b', null, null, null, 'a'), rec('c', null, null, null, 'a'), rec('d', null, null, null, 'd')], c, 'parent', read)
  assert.deepEqual(flatten(list, new Set()).map(n => n.id).sort(), ['a', 'b', 'c', 'd'])
})
test('項目でまとめる', () => {
  const list = build([rec('a', '2026-04-01', '2026-04-02', 50, null, { g: 'x' }), rec('b', '2026-04-03', '2026-04-04', 50, null, { g: null }), rec('c', '2026-04-05', '2026-04-06', 100, null, { g: 'x' })], { ...c, tree: 'g' }, 'group', read)
  assert.deepEqual(list.map(n => [n.group, n.children.length, n.progress]), [['x', 2, 0.75], [null, 1, 0.5]])
})
test('予定と実績、遅れ、進捗線', () => {
  const [n] = build([rec('a', '2026-04-01', '2026-04-10', 20)], c, undefined, read)
  const today = toDay('2026-04-06')
  assert.equal(planned([n], today), 0.5)
  assert.equal(average([n]), 0.2)
  assert.equal(linePoint(n, today), n.start + 2)
  assert.equal(late(n, today), false)
  assert.equal(late(n, toDay('2026-04-11')), true)
  const [done, future] = build([rec('a', '2026-03-01', '2026-03-10', 100), rec('b', '2026-05-01', '2026-05-10', 0)], c, undefined, read)
  assert.deepEqual([linePoint(done, today), linePoint(future, today)], [today, today])
  assert.equal(isRatio(false, ['0.5', null, '1']), true)
  assert.equal(isRatio(false, ['50']), false)
  assert.equal(isRatio(true, ['1']), false)
})
test('目盛りは期間をすき間なく埋める', () => {
  const [from, to] = range(build([rec('a', '2026-04-15', '2027-01-20', 0)], c, undefined, read), toDay('2026-04-01'))
  assert.deepEqual([fromDay(from), fromDay(to)], ['2026-04-01', '2027-02-01'])
  for (const scale of ['day', 'week', 'month']) for (const list of Object.values(ticks(from, to, scale))) {
    assert.equal(list[0].from, from)
    assert.equal(list.at(-1).to, to)
    list.slice(1).forEach((t, i) => assert.equal(t.from, list[i].to))
  }
})
