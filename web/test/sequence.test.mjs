import assert from 'node:assert/strict'
import test from 'node:test'
import { buildSequence, parseSequence } from '../src/sequence.ts'

const field = (label, type) => ({ id: label, label, type, required: false, unique: false, options: {} })
const fields = [field('分類', 'select'), field('顧客', 'relation'), field('担当', 'user'), field('納[期]', 'date'), field('受付, (日時)', 'datetime'), field('メモ', 'longtext')]
const base = { period: '', first: 4, date: '', by: [], show: false, prefix: '', digits: 4 }

test('選択から式を作る', () => {
  const text = s => buildSequence({ ...base, ...s }, 'text', fields)
  assert.equal(text({}), 'TEXT(SEQ(), "0000")')
  assert.equal(text({ prefix: 'No."', digits: 1 }), '"No.""" & TEXT(SEQ(), "0")')
  assert.equal(text({ period: 'fiscal', show: true }), 'FISCALYEAR(TODAY()) & "-" & TEXT(SEQ(FISCALYEAR(TODAY())), "0000")')
  assert.equal(text({ by: ['分類', '顧客'], period: 'month', date: '納[期]', show: true }), '[分類] & "-" & TEXT([納[期]]], "yyyymm") & "-" & TEXT(SEQ([分類], [顧客], TEXT([納[期]]], "yyyymm")), "0000")')
  assert.equal(buildSequence({ ...base, period: 'fiscal', first: 10, by: ['担当'] }, 'integer', fields), 'SEQ([担当], FISCALYEAR(TODAY(), 10))')
})
test('作った式は、元の選択に戻る', () => {
  let n = 0
  for (const type of ['text', 'integer']) for (const period of ['', 'year', 'fiscal', 'month', 'day']) for (const date of period ? ['', '納[期]', '受付, (日時)'] : ['']) for (const by of [[], ['分類'], ['顧客'], ['顧客', '分類', '担当']])
    for (const first of period === 'fiscal' ? [4, 1, 10] : [4]) for (const show of type === 'text' && (period || by.includes('分類')) ? [false, true] : [false]) for (const prefix of type === 'text' ? ['', 'R-', '"a" & [分類]', 'TEXT(SEQ(), "00")'] : ['']) for (const digits of type === 'text' ? [1, 6] : [4]) {
      const s = { period, first, date, by, show, prefix, digits }, src = buildSequence(s, type, fields)
      assert.deepEqual(parseSequence(src, type, fields), s, src); if (!prefix) assert.deepEqual(parseSequence(src.replace(/ & /g, '&'), type, fields), s, src); n++
    }
  assert.ok(n > 300)
})
test('画面で作れない式は扱わない', () => {
  for (const src of ['', 'TODAY()', 'TEXT(SEQ(), "0000") & "号"', 'TEXT(SEQ()+1, "0000")', 'TEXT(SEQ(MONTH(TODAY())), "0000")', 'TEXT(SEQ([ない]), "0000")', 'TEXT(SEQ([メモ]), "0000")', 'USERNAME() & TEXT(SEQ(), "0000")',
    'TEXT(SEQ(YEAR(TODAY()), [分類]), "0000")', 'TEXT(TODAY(), "yyyy") & "/" & TEXT(SEQ(YEAR(TODAY())), "0000")', 'TEXT(SEQ(YEAR(TODAY()), YEAR([納[期]]])), "0000")']) assert.equal(parseSequence(src, 'text', fields), undefined, src)
  assert.equal(parseSequence('SEQ() + SEQ()', 'integer', fields), undefined)
})
