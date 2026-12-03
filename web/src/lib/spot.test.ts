import assert from 'node:assert/strict'
import { test } from 'node:test'
import { buildLink, buildLinks, escapeAttr, visibleMidY, type Rect } from './spot.ts'

const clip = (top: number, bottom: number, left = 0, right = 400): Rect => ({ left, top, right, bottom })

test('属性选择器转义引号与反斜杠', () => {
  assert.equal(escapeAttr('claude:abc'), 'claude:abc')
  assert.equal(escapeAttr('a"]{x}\\'), 'a\\"]{x}\\\\')
})

test('可见中点：完全可见取中心，部分裁切取可见段中心，完全滚出返回 null', () => {
  const c = clip(100, 500)
  assert.equal(visibleMidY(clip(200, 286), c), 243)
  assert.equal(visibleMidY(clip(60, 140), c), 120)
  assert.equal(visibleMidY(clip(460, 540), c), 480)
  assert.equal(visibleMidY(clip(10, 100), c), null)
  assert.equal(visibleMidY(clip(500, 586), c), null)
})

test('单条连线：起点在卡片右缘、终点在泳道左缘，生成平滑贝塞尔路径', () => {
  const origin = { left: 20, top: 80 }
  const askClip = clip(100, 700, 20, 320)
  const laneClip = clip(100, 700, 344, 900)
  const ask = clip(120, 206, 20, 312)
  const lane = clip(260, 360, 344, 880)
  const link = buildLink('req:R-1', ask, askClip, lane, laneClip, origin)
  assert.ok(link)
  assert.equal(link.id, 'req:R-1')
  assert.equal(link.x1, 292)
  assert.equal(link.y1, 83)
  assert.equal(link.x2, 324)
  assert.equal(link.y2, 230)
  assert.equal(link.d, 'M 292 83 C 308 83, 308 230, 324 230')
})

test('端点滚出视野或竖排（泳道不在卡片右侧）时不生成连线', () => {
  const origin = { left: 0, top: 0 }
  const askClip = clip(100, 400, 0, 300)
  const laneClip = clip(100, 400, 324, 900)
  assert.equal(buildLink('a', clip(10, 90, 0, 290), askClip, clip(150, 250, 324, 800), laneClip, origin), null)
  assert.equal(buildLink('a', clip(150, 236, 0, 290), askClip, clip(420, 520, 324, 800), laneClip, origin), null)
  // 手机竖排：泳道左缘不在卡片右缘右侧
  assert.equal(buildLink('a', clip(150, 236, 0, 360), askClip, clip(260, 360, 0, 360), clip(100, 600, 0, 360), origin), null)
})

test('同一会话有多张待处理卡片时只为可见卡片生成连线', () => {
  const origin = { left: 0, top: 0 }
  const askClip = clip(100, 400, 0, 300)
  const laneClip = clip(100, 400, 320, 900)
  const lane = clip(180, 280, 320, 860)
  const links = buildLinks(
    [
      { id: 'dec:D-1', rect: clip(110, 196, 0, 290) },
      { id: 'req:R-2', rect: clip(210, 296, 0, 290) },
      { id: 'dec:D-3', rect: clip(420, 506, 0, 290) }, // 滚出底部
    ],
    askClip,
    lane,
    laneClip,
    origin,
  )
  assert.equal(links.length, 2)
  assert.deepEqual(
    links.map((x) => x.id),
    ['dec:D-1', 'req:R-2'],
  )
})
