import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { isGlobalNavActive, resolveSettingsTab } from './settingsNav.ts'

const cats = [
  { id: 'devices' },
  { id: 'harness' },
  { id: 'notify' },
  { id: 'access' },
  { id: 'about' },
] as const

describe('settingsNav (R-576)', () => {
  it('无 tab 参数时：手机端不直接展开子页（open=false），桌面端按 defaultTab 默认选中 harness', () => {
    const r = resolveSettingsTab(cats, null, 'harness')
    assert.equal(r.open, false)
    assert.equal(r.cur.id, 'harness')
  })

  it('带有效 tab 深链时直接打开对应分组（open=true）', () => {
    const access = resolveSettingsTab(cats, 'access', 'harness')
    assert.equal(access.open, true)
    assert.equal(access.cur.id, 'access')

    const devices = resolveSettingsTab(cats, 'devices', 'harness')
    assert.equal(devices.open, true)
    assert.equal(devices.cur.id, 'devices')
  })

  it('无效 tab 参数不展开子页，回退到默认分组', () => {
    const r = resolveSettingsTab(cats, 'nonexistent', 'harness')
    assert.equal(r.open, false)
    assert.equal(r.cur.id, 'harness')
  })

  it('不传 defaultTab 时回退到第一项（项目设置 / 工作空间设置）', () => {
    const r = resolveSettingsTab(cats, null)
    assert.equal(r.open, false)
    assert.equal(r.cur.id, 'devices')
  })

  it('全局导航高亮：/settings 无 tab 高亮「设置」，?tab=devices 高亮「设备」，其余 tab 高亮「设置」', () => {
    assert.equal(isGlobalNavActive('settings', '/settings', null), true)
    assert.equal(isGlobalNavActive('devices', '/settings', null), false)

    assert.equal(isGlobalNavActive('devices', '/settings', 'devices'), true)
    assert.equal(isGlobalNavActive('settings', '/settings', 'devices'), false)

    assert.equal(isGlobalNavActive('settings', '/settings', 'access'), true)
    assert.equal(isGlobalNavActive('devices', '/settings', 'access'), false)

    assert.equal(isGlobalNavActive('secrets', '/secrets', null), true)
    assert.equal(isGlobalNavActive('settings', '/secrets', null), false)
  })
})
