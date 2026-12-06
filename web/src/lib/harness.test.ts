import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  CACHE_HOLD_MAX,
  CACHE_HOLD_MIN,
  CONTEXT_RELAY_MAX,
  HARNESS_IDS,
  HARNESS_SPECS,
  cacheHoldMapOf,
  extraCacheHoldTools,
  harnessSpecOf,
  isContextRelayDirty,
  isHarnessCardDirty,
  isHarnessId,
  mergeCacheHolds,
  mergeContextRelayPatch,
  mergeIdleOfflinePatch,
  mergeWaitMaxPatch,
  parseStrictInt,
  serverContextRelayOf,
  serverIdleOfflineOf,
  serverWaitMaxOf,
  validateCacheHold,
  validateContextRelay,
  validateIdleOffline,
  validateWaitMax,
} from './harness.ts'

test('内置 Harness 列表与能力矩阵符合规格', () => {
  assert.deepEqual([...HARNESS_IDS], ['claude', 'codex', 'agy', 'dsh'])
  assert.equal(HARNESS_SPECS.length, 4)

  const claude = harnessSpecOf('claude')!
  assert.equal(claude.capabilities.waitMode, 'background')
  assert.deepEqual(claude.capabilities.waitMax, { def: 55, min: 5, max: 720 })
  assert.deepEqual(claude.capabilities.idleOffline, { def: 240, min: 60, max: 1440 })
  assert.equal(claude.capabilities.cacheHold.hasNativeTier, true)

  const codex = harnessSpecOf('codex')!
  assert.equal(codex.capabilities.waitMode, 'foreground')
  assert.deepEqual(codex.capabilities.waitMax, { def: 480, min: 5, max: 1440 })
  assert.deepEqual(codex.capabilities.idleOffline, { def: 240, min: 60, max: 1440 })
  assert.equal(codex.capabilities.cacheHold.hasNativeTier, false)

  const agy = harnessSpecOf('agy')!
  assert.equal(agy.capabilities.waitMode, 'background')
  assert.deepEqual(agy.capabilities.waitMax, { def: 480, min: 5, max: 1440 })
  assert.deepEqual(agy.capabilities.idleOffline, { def: 240, min: 60, max: 1440 })
  assert.equal(agy.capabilities.cacheHold.hasNativeTier, false)

  const dsh = harnessSpecOf('dsh')!
  assert.equal(dsh.capabilities.waitMode, 'auto')
  assert.equal(dsh.capabilities.waitMax, null)
  assert.equal(dsh.capabilities.idleOffline, null)
  assert.equal(dsh.capabilities.cacheHold.hasNativeTier, false)

  assert.equal(isHarnessId('claude'), true)
  assert.equal(isHarnessId('unknown'), false)
  assert.equal(harnessSpecOf('unknown'), undefined)
})

test('parseStrictInt 只接受非负整数字符串', () => {
  assert.equal(parseStrictInt('55'), 55)
  assert.equal(parseStrictInt('  480 '), 480)
  assert.equal(parseStrictInt('0'), 0)
  assert.equal(parseStrictInt(''), null)
  assert.equal(parseStrictInt('-5'), null)
  assert.equal(parseStrictInt('12.5'), null)
  assert.equal(parseStrictInt('60m'), null)
})

test('validateWaitMax 按各 Harness 范围校验且 DSH 返回 null', () => {
  const claude = harnessSpecOf('claude')!
  const codex = harnessSpecOf('codex')!
  const dsh = harnessSpecOf('dsh')!

  assert.deepEqual(validateWaitMax(claude, '5'), { ok: true, value: 5 })
  assert.deepEqual(validateWaitMax(claude, '720'), { ok: true, value: 720 })
  assert.deepEqual(validateWaitMax(claude, '4'), { ok: false, min: 5, max: 720 })
  assert.deepEqual(validateWaitMax(claude, '721'), { ok: false, min: 5, max: 720 })
  assert.deepEqual(validateWaitMax(claude, ''), { ok: false, min: 5, max: 720 })

  assert.deepEqual(validateWaitMax(codex, '1440'), { ok: true, value: 1440 })
  assert.deepEqual(validateWaitMax(codex, '1441'), { ok: false, min: 5, max: 1440 })

  assert.equal(validateWaitMax(dsh, '60'), null)
})

test('validateCacheHold 允许留空并校验 1～10080 整数', () => {
  assert.deepEqual(validateCacheHold(''), { ok: true, value: undefined })
  assert.deepEqual(validateCacheHold('   '), { ok: true, value: undefined })
  assert.deepEqual(validateCacheHold('1'), { ok: true, value: 1 })
  assert.deepEqual(validateCacheHold('10080'), { ok: true, value: 10080 })
  assert.deepEqual(validateCacheHold('0'), { ok: false, min: CACHE_HOLD_MIN, max: CACHE_HOLD_MAX })
  assert.deepEqual(validateCacheHold('10081'), { ok: false, min: CACHE_HOLD_MIN, max: CACHE_HOLD_MAX })
  assert.deepEqual(validateCacheHold('3.5'), { ok: false, min: CACHE_HOLD_MIN, max: CACHE_HOLD_MAX })
  assert.deepEqual(validateCacheHold('-1'), { ok: false, min: CACHE_HOLD_MIN, max: CACHE_HOLD_MAX })
})

test('serverWaitMaxOf 与 mergeWaitMaxPatch 保留其他工具配置且不包含 DSH', () => {
  const claude = harnessSpecOf('claude')!
  const dsh = harnessSpecOf('dsh')!
  assert.equal(serverWaitMaxOf(claude, undefined), 55)
  assert.equal(serverWaitMaxOf(claude, { claude: 120 }), 120)
  assert.equal(serverWaitMaxOf(claude, { claude: 0 }), 55)
  assert.equal(serverWaitMaxOf(dsh, { dsh: 60 }), undefined)

  assert.deepEqual(mergeWaitMaxPatch({ claude: 90, codex: 600, agy: 360 }, 'codex', 720), {
    claude: 90,
    codex: 720,
    agy: 360,
  })
  assert.deepEqual(mergeWaitMaxPatch(undefined, 'claude', 120), {
    claude: 120,
    codex: 480,
    agy: 480,
  })
})

test('cacheHoldMapOf、extraCacheHoldTools 与 mergeCacheHolds 无损保留其他来源', () => {
  assert.deepEqual(cacheHoldMapOf([{ tool: 'codex', minutes: 60 }, { tool: 'dsh', minutes: 0 }]), { codex: 60 })

  assert.deepEqual(
    extraCacheHoldTools({
      tools: ['claude', 'codex', 'custom-b', 'agy'],
      holds: [{ tool: 'custom-a', minutes: 30 }, { tool: 'dsh', minutes: 45 }],
    }),
    ['custom-a', 'custom-b'],
  )

  const merged = mergeCacheHolds(
    [
      { tool: 'codex', minutes: 60 },
      { tool: 'custom-a', minutes: 30 },
    ],
    { agy: 120, codex: undefined },
  )
  assert.deepEqual(merged, [
    { tool: 'agy', minutes: 120 },
    { tool: 'custom-a', minutes: 30 },
  ])
})

test('isHarnessCardDirty 准确检测改动与非法输入', () => {
  const claude = harnessSpecOf('claude')!
  const dsh = harnessSpecOf('dsh')!

  assert.equal(isHarnessCardDirty(claude, { waitMax: '55', cacheHold: '' }, { waitMax: 55, cacheHold: undefined }), false)
  assert.equal(isHarnessCardDirty(claude, { waitMax: '60', cacheHold: '' }, { waitMax: 55, cacheHold: undefined }), true)
  assert.equal(isHarnessCardDirty(claude, { waitMax: '55', cacheHold: '30' }, { waitMax: 55, cacheHold: undefined }), true)
  assert.equal(isHarnessCardDirty(claude, { waitMax: '55', cacheHold: '' }, { waitMax: 55, cacheHold: 30 }), true)
  assert.equal(isHarnessCardDirty(claude, { waitMax: '55', cacheHold: '0' }, { waitMax: 55, cacheHold: undefined }), true)

  assert.equal(isHarnessCardDirty(dsh, { waitMax: '', cacheHold: '45' }, { waitMax: undefined, cacheHold: 45 }), false)
  assert.equal(isHarnessCardDirty(dsh, { waitMax: '', cacheHold: '' }, { waitMax: undefined, cacheHold: 45 }), true)
})

test('上下文快满提醒阈值：默认值、严格递增校验、合并与脏检测（R-426 / R-640）', () => {
  const agy = harnessSpecOf('agy')!
  const claude = harnessSpecOf('claude')!
  assert.equal(agy.capabilities.contextRelay.autoSpawn, true)
  assert.equal(claude.capabilities.contextRelay.autoSpawn, false)
  assert.deepEqual(serverContextRelayOf(agy, undefined), { enabled: true, warn: 150_000, advise: 300_000, limit: 400_000 })
  assert.deepEqual(serverContextRelayOf(claude, undefined), { enabled: false, warn: 240_000, advise: 300_000, limit: 400_000 })

  assert.deepEqual(validateContextRelay({ enabled: true, warn: '150000', advise: '300000', limit: '400000' }), {
    ok: true,
    value: { enabled: true, warn: 150_000, advise: 300_000, limit: 400_000 },
  })
  assert.deepEqual(validateContextRelay({ enabled: true, warn: '0', advise: '300000', limit: '400000' }), { ok: false, code: 'positive' })
  assert.deepEqual(validateContextRelay({ enabled: true, warn: '300000', advise: '300000', limit: '400000' }), { ok: false, code: 'order' })
  assert.deepEqual(validateContextRelay({ enabled: true, warn: '200000', advise: '420000', limit: '400000' }), { ok: false, code: 'order' })
  assert.deepEqual(validateContextRelay({ enabled: true, warn: '200000', advise: '300000', limit: String(CONTEXT_RELAY_MAX + 1) }), { ok: false, code: 'max' })

  const merged = mergeContextRelayPatch(undefined, 'claude', { enabled: true, warn: 180_000, advise: 240_000, limit: 320_000 })
  assert.deepEqual(merged.claude, { enabled: true, warn: 180_000, advise: 240_000, limit: 320_000 })
  assert.deepEqual(merged.agy, { enabled: true, warn: 150_000, advise: 300_000, limit: 400_000 })

  const server = serverContextRelayOf(agy, undefined)
  assert.equal(isContextRelayDirty({ enabled: true, warn: '150000', advise: '300000', limit: '400000' }, server), false)
  assert.equal(isContextRelayDirty({ enabled: false, warn: '150000', advise: '300000', limit: '400000' }, server), true)
  assert.equal(isContextRelayDirty({ enabled: true, warn: '250000', advise: '300000', limit: '400000' }, server), true)
})

test('空等下线按工具默认值、范围校验、合并与脏检测（R-436）', () => {
  const agy = harnessSpecOf('agy')!
  const dsh = harnessSpecOf('dsh')!

  assert.equal(serverIdleOfflineOf(agy, undefined), 240)
  assert.equal(serverIdleOfflineOf(agy, { agy: 120 }), 120)
  assert.equal(serverIdleOfflineOf(agy, { agy: 0 }), 240)
  assert.equal(serverIdleOfflineOf(dsh, { dsh: 120 }), undefined)

  assert.deepEqual(validateIdleOffline(agy, '60'), { ok: true, value: 60 })
  assert.deepEqual(validateIdleOffline(agy, '1440'), { ok: true, value: 1440 })
  assert.deepEqual(validateIdleOffline(agy, '59'), { ok: false, min: 60, max: 1440 })
  assert.deepEqual(validateIdleOffline(agy, '1441'), { ok: false, min: 60, max: 1440 })
  assert.deepEqual(validateIdleOffline(agy, ''), { ok: false, min: 60, max: 1440 })
  assert.equal(validateIdleOffline(dsh, '240'), null)

  assert.deepEqual(mergeIdleOfflinePatch({ claude: 180, codex: 300, agy: 240 }, 'agy', 120), {
    claude: 180,
    codex: 300,
    agy: 120,
  })
  assert.deepEqual(mergeIdleOfflinePatch(undefined, 'claude', 180), {
    claude: 180,
    codex: 240,
    agy: 240,
  })

  assert.equal(
    isHarnessCardDirty(agy, { waitMax: '480', idleOffline: '240', cacheHold: '' }, { waitMax: 480, idleOffline: 240, cacheHold: undefined }),
    false,
  )
  assert.equal(
    isHarnessCardDirty(agy, { waitMax: '480', idleOffline: '180', cacheHold: '' }, { waitMax: 480, idleOffline: 240, cacheHold: undefined }),
    true,
  )
})
