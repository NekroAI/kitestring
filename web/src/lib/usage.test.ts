import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  fmtApproxMoney,
  fmtHitPct,
  fmtMoneyValue,
  fmtSharePct,
  fmtTokens,
  filterSubagents,
  sortSubagents,
  subagentPickKey,
  subagentShares,
  fmtTrendBucketRange,
  hitBadgeTone,
  sortUsageRows,
  splitPercents,
  tokenSharePct,
  trendAxisLabelSet,
} from './usage.ts'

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

test('Token 四项占比计算', () => {
  assert.equal(tokenSharePct(0, 1000), '0%')
  assert.equal(tokenSharePct(2, 1000), '<1%')
  assert.equal(tokenSharePct(250, 1000), '25%')
  assert.equal(tokenSharePct(998, 1000), '99.9%')
  assert.equal(tokenSharePct(1000, 1000), '100%')
})

test('多维归因列头排序与空值置底', () => {
  const rows = [
    { id: 'a', estimated_cost: 12, total_tokens: 1000, fresh_tokens: 400, input_tokens: 100, output_tokens: 50, cache_hit_rate: 0.9, requests: 10, cold_starts: 2 },
    { id: 'b', estimated_cost: undefined, total_tokens: 5000, fresh_tokens: 900, input_tokens: 300, output_tokens: 200, cache_hit_rate: null, requests: 30, cold_starts: 0 },
    { id: 'c', estimated_cost: 3, total_tokens: 2000, fresh_tokens: 200, input_tokens: 50, output_tokens: 80, cache_hit_rate: 0.6, requests: 5, cold_starts: 5 },
  ]
  // 费用降序 / 升序：未定价始终排末尾
  assert.deepEqual(sortUsageRows(rows, 'cost', 'desc').map((r) => r.id), ['a', 'c', 'b'])
  assert.deepEqual(sortUsageRows(rows, 'cost', 'asc').map((r) => r.id), ['c', 'a', 'b'])
  // 总 Token / 输入 / 输出 / 冷启动排序
  assert.deepEqual(sortUsageRows(rows, 'total', 'desc').map((r) => r.id), ['b', 'c', 'a'])
  assert.deepEqual(sortUsageRows(rows, 'input', 'asc').map((r) => r.id), ['c', 'a', 'b'])
  assert.deepEqual(sortUsageRows(rows, 'output', 'desc').map((r) => r.id), ['b', 'c', 'a'])
  assert.deepEqual(sortUsageRows(rows, 'cold_starts', 'desc').map((r) => r.id), ['c', 'a', 'b'])
  assert.deepEqual(sortUsageRows(rows, 'hit_rate', 'asc').map((r) => r.id), ['c', 'a', 'b'])
})

test('长跨度趋势分桶起止格式化', () => {
  const weekStart = new Date(2026, 10, 2, 0, 0, 0).getTime()
  const weekEnd = new Date(2026, 10, 9, 0, 0, 0).getTime()
  assert.equal(fmtTrendBucketRange(weekStart, weekEnd, 'week', '11/02'), '2026/11/02 – 11/08')

  const monthStart = new Date(2026, 9, 1, 0, 0, 0).getTime()
  const monthEnd = new Date(2026, 10, 1, 0, 0, 0).getTime()
  assert.equal(fmtTrendBucketRange(monthStart, monthEnd, 'month', '2026/10'), '2026 年 10 月（10/01 – 10/31）')
})

test('子任务明细筛选、排序与占比（R-649）', () => {
  const rows = [
    { id: 'a', role: 'pm', model: 'claude-opus-5-5', pick: 'set', estimated_cost: 3, total_tokens: 100, duration_ms: 60_000 },
    { id: 'b', role: 'pm', model: 'claude-sonnet-5-5', pick: 'inherit', estimated_cost: 9, total_tokens: 50, duration_ms: null },
    { id: 'c', role: '', model: 'gemini-4-hydrogen-tiered-high', pick: '', estimated_cost: null, total_tokens: 900, duration_ms: 120_000 },
  ]
  assert.equal(subagentPickKey(''), 'unknown')
  assert.deepEqual(filterSubagents(rows, { role: 'pm', model: '', pick: '' }).map((r) => r.id), ['a', 'b'])
  assert.deepEqual(filterSubagents(rows, { role: '__none__', model: '', pick: '' }).map((r) => r.id), ['c'])
  assert.deepEqual(filterSubagents(rows, { role: '', model: '', pick: 'unknown' }).map((r) => r.id), ['c'])
  assert.deepEqual(filterSubagents(rows, { role: '', model: 'claude-opus-5-5', pick: 'set' }).map((r) => r.id), ['a'])
  assert.deepEqual(sortSubagents(rows, 'cost').map((r) => r.id), ['b', 'a', 'c'])
  assert.deepEqual(sortSubagents(rows, 'duration').map((r) => r.id), ['c', 'a', 'b'])
  assert.deepEqual(sortSubagents(rows, 'total').map((r) => r.id), ['c', 'a', 'b'])
  const priced = subagentShares([
    { estimated_cost: 3, priced: true, has_unpriced: false, total_tokens: 1 },
    { estimated_cost: 1, priced: true, has_unpriced: false, total_tokens: 99 },
  ])
  assert.equal(priced.basis, 'cost')
  assert.deepEqual(priced.pcts, [75, 25])
  const mixed = subagentShares([
    { estimated_cost: 3, priced: true, has_unpriced: false, total_tokens: 1 },
    { estimated_cost: null, priced: false, has_unpriced: true, total_tokens: 3 },
  ])
  assert.equal(mixed.basis, 'total')
  assert.deepEqual(mixed.pcts, [25, 75])
  assert.equal(fmtSharePct(0.4), '<1%')
  assert.equal(fmtSharePct(33.4), '33%')
})
