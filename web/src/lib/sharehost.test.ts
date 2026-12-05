// 分享地址（R-622）：按 Hub 加的标记判断；分享地址上超过 Cloudflare 免费版上限的文件先挡。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { onShareHost, shareHostTooBig, SHARE_HOST_UPLOAD_MB } from './sharehost.ts'

test('按 Hub 加的标记判断', () => {
  assert.equal(onShareHost({ querySelector: () => null } as unknown as Document), false)
  assert.equal(onShareHost({ querySelector: (s: string) => (s === 'meta[name="ks-share-host"]' ? ({} as Element) : null) } as unknown as Document), true)
})

test('分享地址上超过上限才提示', () => {
  const msg = (mb: number) => `>${mb}`
  const max = SHARE_HOST_UPLOAD_MB * 1024 * 1024
  assert.equal(shareHostTooBig(max + 1, msg, true), '>100')
  assert.equal(shareHostTooBig(max, msg, true), '')
  assert.equal(shareHostTooBig(max + 1, msg, false), '')
})
