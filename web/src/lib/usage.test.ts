import { test } from 'node:test'
import assert from 'node:assert/strict'
import { fmtApproxMoney, fmtHitPct, fmtMoneyValue, fmtTokens, hitBadgeTone, splitPercents, trendAxisLabelSet } from './usage.ts'

test('token 格式化', () => {
  assert.equal(fmtTokens(0), '0')
  assert.equal(fmtTokens(512), '512')
  assert.equal(fmtTokens(12_400), '12k')
  assert.equal(fmtTokens(1_250_000), '1.25M')
  assert.equal(fmtTokens(24_000_000), '24M')
  assert.equal(fmtTokens(1_500_000_000), '1.5B')
})

test('估算金额统一标「约」', () => {
  assert.equal(fmtMoneyValue(0.004, '$'), '<$0.01')
  assert.equal(fmtMoneyValue(12.345, '$'), '$12.35')
  assert.equal(fmtMoneyValue(1234.5, '¥'), '¥1235')
  assert.equal(fmtApproxMoney(12.34, '$'), '约 $12.34')
  assert.equal(fmtApproxMoney(0.002, '¥'), '约 <¥0.01')
  assert.equal(fmtApproxMoney(null, '$'), '')
})

test('缓存命中率与语义色', () => {
  assert.equal(fmtHitPct(null), '—')
  assert.equal(fmtHitPct(0.952), '95%')
  assert.equal(fmtHitPct(0.994), '99.4%')
  assert.equal(hitBadgeTone(null), 'neutral')
  assert.equal(hitBadgeTone(0.92), 'run')
  assert.equal(hitBadgeTone(0.75), 'wait')
  assert.equal(hitBadgeTone(0.42), 'reply')
})

test('主会话与子任务占比', () => {
  assert.deepEqual(splitPercents(0, 0), { mainPct: 100, subPct: 0 })
  assert.deepEqual(splitPercents(750, 250), { mainPct: 75, subPct: 25 })
})

test('趋势横轴刻度抽稀始终含首尾', () => {
  const s7 = trendAxisLabelSet(7, 8)
  assert.equal(s7.size, 7)
  const s30 = trendAxisLabelSet(30, 8)
  assert.ok(s30.has(0))
  assert.ok(s30.has(29))
  assert.ok(s30.size <= 8)
})
