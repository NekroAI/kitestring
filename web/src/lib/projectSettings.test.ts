import assert from 'node:assert/strict'
import { describe, it } from 'node:test'
import { buildIdleTogglePatch, clampDevIdleMinutes, parseIdleOfflineMinutes } from './projectSettings.ts'

describe('projectSettings (R-475)', () => {
  it('clamps dev idle minutes within 5..720 and defaults to 30', () => {
    assert.equal(clampDevIdleMinutes(''), 30)
    assert.equal(clampDevIdleMinutes('2'), 5)
    assert.equal(clampDevIdleMinutes('45'), 45)
    assert.equal(clampDevIdleMinutes('999'), 720)
  })

  it('validates idle offline minutes as blank (0) or integer 60..1440', () => {
    assert.deepEqual(parseIdleOfflineMinutes(''), { ok: true, value: 0 })
    assert.deepEqual(parseIdleOfflineMinutes('   '), { ok: true, value: 0 })
    assert.deepEqual(parseIdleOfflineMinutes('60'), { ok: true, value: 60 })
    assert.deepEqual(parseIdleOfflineMinutes('1440'), { ok: true, value: 1440 })
    assert.deepEqual(parseIdleOfflineMinutes('59'), { ok: false })
    assert.deepEqual(parseIdleOfflineMinutes('1441'), { ok: false })
    assert.deepEqual(parseIdleOfflineMinutes('90.5'), { ok: false })
  })

  it('omits minute fields when switches are off so server preserves custom values', () => {
    const res = buildIdleTogglePatch({
      devIdleEnabled: false,
      devIdleRaw: '45',
      idleOfflineEnabled: false,
      idleOfflineRaw: '12', // invalid draft should not block saving when disabled
    })
    assert.equal(res.ok, true)
    if (res.ok) {
      assert.deepEqual(res.patch, {
        dev_idle_enabled: false,
        idle_offline_enabled: false,
      })
    }
  })

  it('blocks saving when idle offline is enabled and value is out of range', () => {
    const res = buildIdleTogglePatch({
      devIdleEnabled: true,
      devIdleRaw: '45',
      idleOfflineEnabled: true,
      idleOfflineRaw: '30',
    })
    assert.deepEqual(res, { ok: false, offlineBad: true })
  })

  it('includes both minute fields and auto-stop flag when switches are enabled', () => {
    const res = buildIdleTogglePatch({
      devIdleEnabled: true,
      devIdleAutoStop: false,
      devIdleRaw: '60',
      idleOfflineEnabled: true,
      idleOfflineRaw: '180',
    })
    assert.deepEqual(res, {
      ok: true,
      patch: {
        dev_idle_enabled: true,
        dev_idle_auto_stop: false,
        dev_idle_minutes: 60,
        idle_offline_enabled: true,
        idle_offline_minutes: 180,
      },
    })
  })

  it('omits dev_idle_auto_stop when devIdleEnabled is off so server preserves custom toggle', () => {
    const res = buildIdleTogglePatch({
      devIdleEnabled: false,
      devIdleAutoStop: false,
      devIdleRaw: '30',
      idleOfflineEnabled: true,
      idleOfflineRaw: '',
    })
    assert.deepEqual(res, {
      ok: true,
      patch: {
        dev_idle_enabled: false,
        idle_offline_enabled: true,
        idle_offline_minutes: 0,
      },
    })
  })
})
