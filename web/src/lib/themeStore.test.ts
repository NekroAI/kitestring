import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createThemeStore, parseTheme, resolveDark, THEME_KEY } from './themeStore.ts'

function mem(init: Record<string, string> = {}) {
  const m = new Map(Object.entries(init))
  return { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v), m }
}

test('parseTheme：合法值原样返回，非法值回退跟随系统', () => {
  assert.equal(parseTheme('system'), 'system')
  assert.equal(parseTheme('light'), 'light')
  assert.equal(parseTheme('dark'), 'dark')
  assert.equal(parseTheme('auto'), 'system')
  assert.equal(parseTheme(null), 'system')
  assert.equal(parseTheme(123), 'system')
})

test('resolveDark：按偏好和系统深浅色判定', () => {
  assert.equal(resolveDark('dark', false), true)
  assert.equal(resolveDark('dark', true), true)
  assert.equal(resolveDark('light', false), false)
  assert.equal(resolveDark('light', true), false)
  assert.equal(resolveDark('system', true), true)
  assert.equal(resolveDark('system', false), false)
})

test('读取持久化偏好，默认跟随系统', () => {
  assert.equal(createThemeStore(mem()).get(), 'system')
  assert.equal(createThemeStore(mem({ [THEME_KEY]: '"dark"' })).get(), 'dark')
  assert.equal(createThemeStore(mem({ [THEME_KEY]: '"light"' })).get(), 'light')
  assert.equal(createThemeStore(mem({ [THEME_KEY]: 'broken' })).get(), 'system')
})

test('多处订阅立即同步并写入存储', () => {
  const s = mem()
  const store = createThemeStore(s)
  const seenA: string[] = []
  const seenB: string[] = []
  const offA = store.subscribe(() => seenA.push(store.get()))
  store.subscribe(() => seenB.push(store.get()))

  store.set('dark')
  assert.equal(store.get(), 'dark')
  assert.equal(s.m.get(THEME_KEY), '"dark"')
  assert.deepEqual(seenA, ['dark'])
  assert.deepEqual(seenB, ['dark'])

  // 重复设同一值不重复通知
  store.set('dark')
  assert.deepEqual(seenA, ['dark'])

  // 取消一处订阅后，另一处照常同步
  offA()
  store.set('light')
  assert.deepEqual(seenA, ['dark'])
  assert.deepEqual(seenB, ['dark', 'light'])
  assert.equal(s.m.get(THEME_KEY), '"light"')
})

test('跨标签页 storage 事件同步', () => {
  const store = createThemeStore(mem({ [THEME_KEY]: '"light"' }))
  assert.equal(store.get(), 'light')
  const seen: string[] = []
  store.subscribe(() => seen.push(store.get()))

  store.syncFromStorage('"dark"')
  assert.equal(store.get(), 'dark')
  assert.deepEqual(seen, ['dark'])

  // 清空时回到跟随系统
  store.syncFromStorage(null)
  assert.equal(store.get(), 'system')
  assert.deepEqual(seen, ['dark', 'system'])
})

test('存储抛错时安全回退且不崩溃', () => {
  const bad = {
    getItem: () => {
      throw new Error('denied')
    },
    setItem: () => {
      throw new Error('denied')
    },
  }
  const store = createThemeStore(bad)
  assert.equal(store.get(), 'system')
  assert.doesNotThrow(() => store.set('dark'))
  assert.equal(store.get(), 'dark')
})
