import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  LEGACY_KEY,
  readCollapsed,
  readSidebarCollapsed,
  sidebarKey,
  tierOf,
  workspaceSidebarKey,
  writeCollapsed,
  writeSidebarCollapsed,
} from './sidebar.ts'

function mem(init: Record<string, string> = {}) {
  const m = new Map(Object.entries(init))
  return { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v), m }
}

test('宽度档', () => {
  assert.equal(tierOf(768), 'tablet')
  assert.equal(tierOf(1024), 'tablet')
  assert.equal(tierOf(1179), 'tablet')
  assert.equal(tierOf(1180), 'wide')
  assert.equal(tierOf(2560), 'wide')
})

test('没记过：平板折叠、宽屏展开', () => {
  const s = mem()
  assert.equal(readCollapsed('tablet', s), true)
  assert.equal(readCollapsed('wide', s), false)
  assert.equal(readCollapsed('tablet', null), true)
})

test('手动切换按宽度档分别记住', () => {
  const s = mem()
  writeCollapsed('tablet', false, s)
  assert.equal(readCollapsed('tablet', s), false)
  assert.equal(readCollapsed('wide', s), false) // 宽屏档不受影响，仍是默认
  writeCollapsed('wide', true, s)
  assert.equal(readCollapsed('wide', s), true)
  assert.equal(readCollapsed('tablet', s), false)
  assert.equal(s.m.get(sidebarKey('wide')), 'true')
})

test('旧键只沿用到宽屏档', () => {
  const s = mem({ [LEGACY_KEY]: 'true' })
  assert.equal(readCollapsed('wide', s), true)
  assert.equal(readCollapsed('tablet', s), true) // 平板档本来就默认折叠
  const s2 = mem({ [LEGACY_KEY]: 'false' })
  assert.equal(readCollapsed('tablet', s2), true)
  writeCollapsed('wide', false, s)
  assert.equal(readCollapsed('wide', s), false) // 新键优先
})

test('存储抛错时按默认、写入不报错', () => {
  const bad = {
    getItem: () => {
      throw new Error('denied')
    },
    setItem: () => {
      throw new Error('denied')
    },
  }
  assert.equal(readCollapsed('wide', bad), false)
  assert.equal(readCollapsed('tablet', bad), true)
  assert.doesNotThrow(() => writeCollapsed('tablet', false, bad))
  assert.equal(readCollapsed('tablet', mem({ [sidebarKey('tablet')]: 'garbage' })), true)
})

test('会话工作区独立偏好：默认 68px 收窄，不继承旧键也不覆盖其他页面设置', () => {
  const s = mem({ [LEGACY_KEY]: 'false', [sidebarKey('wide')]: 'false' })
  // 即使默认页面设为宽栏展开，会话工作区初次仍默认收窄
  assert.equal(readSidebarCollapsed('wide', 'workspace', s), true)
  assert.equal(readSidebarCollapsed('tablet', 'workspace', s), true)
  assert.equal(readSidebarCollapsed('wide', 'default', s), false)

  // 手动在会话工作区切回 248px，只写工作区独立键
  writeSidebarCollapsed('wide', 'workspace', false, s)
  assert.equal(s.m.get(workspaceSidebarKey('wide')), 'false')
  assert.equal(readSidebarCollapsed('wide', 'workspace', s), false)
  assert.equal(readSidebarCollapsed('wide', 'default', s), false)

  // 修改默认页面偏好为收窄，不影响会话工作区已保存的展开偏好
  writeSidebarCollapsed('wide', 'default', true, s)
  assert.equal(readSidebarCollapsed('wide', 'default', s), true)
  assert.equal(readSidebarCollapsed('wide', 'workspace', s), false)
})
