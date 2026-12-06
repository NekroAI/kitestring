import { test } from 'node:test'
import assert from 'node:assert/strict'
import { fmtQuotaPct, harnessQuotas, pickAgyQuota, type QuotaDevice } from './agyQuota.ts'

const dev = (id: string, checked: string, buckets: { window: string; remaining: number; reset_at?: string }[], extra: Partial<QuotaDevice> = {}): QuotaDevice => ({
  id,
  name: id,
  agy_quota: { checked_at: checked, groups: [{ name: 'Gemini Models', buckets }] },
  ...extra,
})

test('pickAgyQuota（R-626）：没有设备上报时不显示', () => {
  assert.equal(pickAgyQuota([]), null)
  assert.equal(pickAgyQuota([{ id: 'a', name: 'a' }]), null)
  assert.equal(pickAgyQuota(undefined), null)
})

test('pickAgyQuota（R-626）：取 5 小时与每周里更紧的一项，5 小时排在前面', () => {
  const v = pickAgyQuota([
    dev('mac', '2026-12-06T05:00:00Z', [
      { window: 'weekly', remaining: 0.99, reset_at: '2026-12-13T04:04:29Z' },
      { window: '5h', remaining: 0.97, reset_at: '2026-12-06T09:04:29Z' },
    ]),
  ])!
  assert.ok(Math.abs(v.tightest - 0.97) < 1e-9)
  assert.equal(v.warn5h, false)
  assert.deepEqual(v.groups[0].buckets.map((b) => b.window), ['5h', 'weekly'])
  assert.equal(fmtQuotaPct(v.tightest), '97%')
})

test('pickAgyQuota（R-626）：5 小时额度低于 20% 时提示，跨模型组取最小', () => {
  const d = dev('mac', '2026-12-06T05:00:00Z', [{ window: 'weekly', remaining: 0.9 }])
  d.agy_quota!.groups!.push({ name: 'Claude and GPT models', buckets: [{ window: '5h', remaining: 0.15 }] })
  const v = pickAgyQuota([d])!
  assert.equal(v.warn5h, true)
  assert.equal(fmtQuotaPct(v.tightest), '15%')
})

test('pickAgyQuota（R-626）：每周额度低不触发 5 小时提示', () => {
  const v = pickAgyQuota([dev('mac', '2026-12-06T05:00:00Z', [{ window: 'weekly', remaining: 0.05 }, { window: '5h', remaining: 0.8 }])])!
  assert.equal(v.warn5h, false)
  assert.equal(fmtQuotaPct(v.tightest), '5%')
})

test('pickAgyQuota（R-626）：多台设备取最近上报的，跳过已撤销设备', () => {
  const v = pickAgyQuota([
    dev('old', '2026-12-06T04:00:00Z', [{ window: '5h', remaining: 0.5 }]),
    dev('new', '2026-12-06T05:00:00Z', [{ window: '5h', remaining: 0.4 }]),
    dev('gone', '2026-12-06T06:00:00Z', [{ window: '5h', remaining: 0.1 }], { revoked: true }),
  ])!
  assert.equal(v.device, 'new')
  assert.equal(v.deviceCount, 2)
})

test('pickAgyQuota（R-626）：百分比向下取整并夹在 0~100%', () => {
  assert.equal(fmtQuotaPct(0.999), '99%')
  assert.equal(fmtQuotaPct(1.2), '100%')
  assert.equal(fmtQuotaPct(-1), '0%')
})

test('harnessQuotas（R-626）：按 Harness 分卡，每种额度跨模型组取最紧的一项并记下组名与恢复时间', () => {
  assert.deepEqual(harnessQuotas([]), [])
  const d = dev('mac', '2026-12-06T05:00:00Z', [
    { window: 'weekly', remaining: 0.98, reset_at: '2026-12-13T04:04:29Z' },
    { window: '5h', remaining: 0.95, reset_at: '2026-12-06T09:04:29Z' },
  ])
  d.agy_quota!.groups!.push({ name: 'Claude and GPT models', buckets: [{ window: '5h', remaining: 0.1 }, { window: 'weekly', remaining: 1 }] })
  const [h] = harnessQuotas([d])
  assert.equal(h.harness, 'agy')
  assert.deepEqual(h.windows.map((w) => [w.window, w.group, w.warn]), [
    ['5h', 'Claude and GPT models', true],
    ['weekly', 'Gemini Models', false],
  ])
  assert.equal(h.windows[1].resetAt, '2026-12-13T04:04:29Z')
  assert.equal(h.windows[0].resetAt, null)
})

test('harnessQuotas（R-626）：多台设备各一张卡，新上报的在前，跳过已撤销', () => {
  const list = harnessQuotas([
    dev('old', '2026-12-06T04:00:00Z', [{ window: '5h', remaining: 0.5 }]),
    dev('new', '2026-12-06T05:00:00Z', [{ window: '5h', remaining: 0.4 }]),
    dev('gone', '2026-12-06T06:00:00Z', [{ window: '5h', remaining: 0.1 }], { revoked: true }),
  ])
  assert.deepEqual(list.map((h) => h.device), ['new', 'old'])
})
