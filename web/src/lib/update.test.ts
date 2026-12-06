import { test } from 'node:test'
import assert from 'node:assert/strict'
import { checkUpdate, entryOf, isNewer } from './update.ts'

const page = (hash: string) => `<!doctype html><head><script type="module" crossorigin src="/assets/index-${hash}.js"></script><link rel="modulepreload" href="/assets/vendor-react-Zz9.js"></head>`

test('认出入口脚本的文件名，不把别的块当入口', () => {
  assert.equal(entryOf(page('Ab-12_x')), 'index-Ab-12_x.js')
  assert.equal(entryOf('<script type="module" src="/src/main.tsx"></script>'), '')
  assert.equal(entryOf(''), '')
})

test('入口变了才算有新版本；认不出的一边按没有处理', () => {
  assert.equal(isNewer('index-a.js', 'index-b.js'), true)
  assert.equal(isNewer('index-a.js', 'index-a.js'), false)
  assert.equal(isNewer('', 'index-b.js'), false)
  assert.equal(isNewer('index-a.js', ''), false)
})

test('部署后重新取页面：入口变了提示，没变不提示', async () => {
  assert.equal(await checkUpdate({ current: 'index-old.js', fetchHtml: async () => page('new') }), true)
  assert.equal(await checkUpdate({ current: 'index-old.js', fetchHtml: async () => page('old') }), false)
})

test('取页面失败（断网、返回的不是页面）不提示', async () => {
  assert.equal(await checkUpdate({ current: 'index-old.js', fetchHtml: async () => Promise.reject(new Error('offline')) }), false)
  assert.equal(await checkUpdate({ current: 'index-old.js', fetchHtml: async () => '{"error":"x"}' }), false)
})
