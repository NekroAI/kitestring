import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  firstLine,
  hasDistinctRaw,
  hasExtraStatusDetail,
  isOverflowing,
  observeOverflow,
  plainText,
  type FoldMode,
  type MeasurableElement,
} from './fold.ts'

test('clamp 模式：短文案与容差内不溢出，超出行数时溢出并记住折叠高度', () => {
  const mode: FoldMode = { mode: 'clamp', lines: 2 }

  // 短文案（1 行 / 2 行刚好放下）
  assert.deepEqual(isOverflowing({ scrollHeight: 21, clientHeight: 21 }, mode, { open: false }), {
    overflow: false,
    collapsedHeight: null,
  })
  assert.deepEqual(isOverflowing({ scrollHeight: 42, clientHeight: 42 }, mode, { open: false }), {
    overflow: false,
    collapsedHeight: null,
  })

  // 高分屏 1-2px 子像素误差不误判为溢出
  assert.equal(isOverflowing({ scrollHeight: 44, clientHeight: 42 }, mode, { open: false }).overflow, false)

  // 隐藏元素（display: none）不误判
  assert.equal(isOverflowing({ scrollHeight: 80, clientHeight: 0 }, mode, { open: false }).overflow, false)

  // 3 行截断：scrollHeight > clientHeight + 2
  assert.deepEqual(isOverflowing({ scrollHeight: 63, clientHeight: 42 }, mode, { open: false }), {
    overflow: true,
    collapsedHeight: 42,
  })
})

test('clamp 模式：展开后容器变宽能容纳 2 行时自动隐藏按钮', () => {
  const mode: FoldMode = { mode: 'clamp', lines: 2 }

  // 折叠态测得 3 行溢出，记住 2 行高度 42px
  const folded = isOverflowing({ scrollHeight: 63, clientHeight: 42 }, mode, { open: false })
  assert.equal(folded.overflow, true)
  assert.equal(folded.collapsedHeight, 42)

  // 展开态（line-clamp 移除），窗口仍窄：scrollHeight === clientHeight === 63 > 42 + 2 -> 仍显示「收起」
  const openNarrow = isOverflowing({ scrollHeight: 63, clientHeight: 63 }, mode, {
    open: true,
    collapsedHeight: folded.collapsedHeight,
  })
  assert.equal(openNarrow.overflow, true)

  // 展开态窗口变宽，重排回 2 行（42px <= 42 + 2）-> 不再溢出，按钮自动隐藏
  const openWide = isOverflowing({ scrollHeight: 42, clientHeight: 42 }, mode, {
    open: true,
    collapsedHeight: folded.collapsedHeight,
  })
  assert.equal(openWide.overflow, false)
})

test('height 模式：按 maxHeight + tolerance 判定，兼容默认容差与 Reply 大容差', () => {
  const contextMode: FoldMode = { mode: 'height', maxHeight: 76 }
  assert.equal(isOverflowing({ scrollHeight: 23, clientHeight: 23 }, contextMode, { open: false }).overflow, false)
  assert.equal(isOverflowing({ scrollHeight: 76, clientHeight: 76 }, contextMode, { open: false }).overflow, false)
  assert.equal(isOverflowing({ scrollHeight: 80, clientHeight: 76 }, contextMode, { open: false }).overflow, false)
  assert.equal(isOverflowing({ scrollHeight: 81, clientHeight: 76 }, contextMode, { open: false }).overflow, true)

  // Reply 样式（FOLD=360, tolerance=60）：390px 不值得折叠，425px 才折叠
  const replyMode: FoldMode = { mode: 'height', maxHeight: 360, tolerance: 60 }
  assert.equal(isOverflowing({ scrollHeight: 390, clientHeight: 390 }, replyMode, { open: false }).overflow, false)
  assert.equal(isOverflowing({ scrollHeight: 420, clientHeight: 420 }, replyMode, { open: false }).overflow, false)
  assert.equal(isOverflowing({ scrollHeight: 425, clientHeight: 360 }, replyMode, { open: false }).overflow, true)

  // 展开态容器变宽，高度降到阈值以内 -> 自动隐藏按钮
  assert.equal(isOverflowing({ scrollHeight: 350, clientHeight: 350 }, replyMode, { open: true }).overflow, false)
})

test('observeOverflow：ResizeObserver 响应容器宽窄变化，MutationObserver 响应子树异步更新，卸载时正确 disconnect', () => {
  let resizeCb: (() => void) | null = null
  let mutationCb: (() => void) | null = null
  const observedResize: unknown[] = []
  let roDisconnected = false
  let moDisconnected = false

  class FakeRO {
    constructor(cb: () => void) {
      resizeCb = cb
    }
    observe(target: unknown) {
      observedResize.push(target)
    }
    disconnect() {
      roDisconnected = true
    }
  }
  class FakeMO {
    constructor(cb: () => void) {
      mutationCb = cb
    }
    observe() {}
    disconnect() {
      moDisconnected = true
    }
  }

  const inner = { tag: 'md' }
  const box = { scrollHeight: 120, clientHeight: 76, firstElementChild: inner }
  const history: boolean[] = []
  const mode: FoldMode = { mode: 'height', maxHeight: 76 }

  const stop = observeOverflow(
    box as MeasurableElement,
    () => history.push(isOverflowing(box, mode, { open: false }).overflow),
    { observeInner: true, ResizeObserverCtor: FakeRO, MutationObserverCtor: FakeMO },
  )

  // 初始测量：溢出
  assert.deepEqual(history, [true])
  assert.deepEqual(observedResize, [box, inner])

  // 容器变宽 -> 高度缩到 68px -> ResizeObserver 回调触发重测，自动隐藏展开按钮
  box.scrollHeight = 68
  box.clientHeight = 68
  resizeCb!()
  assert.deepEqual(history, [true, false])

  // 异步 RefChip 标题回填导致换行增加 -> MutationObserver 触发重测，重新显示展开按钮
  box.scrollHeight = 96
  mutationCb!()
  assert.deepEqual(history, [true, false, true])

  stop()
  assert.equal(roDisconnected, true)
  assert.equal(moDisconnected, true)
})

test('statusReq：仅当存在 acceptance 或 detail 超过首行 brief 时才显示「展开需求原文」', () => {
  // 空描述且无验收标准
  assert.equal(hasExtraStatusDetail('', ''), false)
  assert.equal(hasExtraStatusDetail('   \n  ', '   '), false)

  // 仅单行正文（含纯文本、行内 Markdown、多余空行）——已由 brief 完整展示
  assert.equal(hasExtraStatusDetail('修复宽屏误显展开按钮问题', ''), false)
  assert.equal(hasExtraStatusDetail('**修复** `BriefStrip` 按钮误显\n\n', ''), false)
  assert.equal(hasExtraStatusDetail('\n  - 单行要点说明  \n', '  '), false)

  // 多行正文——存在未展示内容
  assert.equal(hasExtraStatusDetail('第一行摘要\n第二行补充细节', ''), true)
  assert.equal(hasExtraStatusDetail('第一段\n\n第二段', ''), true)

  // 无正文但有验收标准，或单行正文 + 验收标准——需要展开看验收标准
  assert.equal(hasExtraStatusDetail('', '1. 单测通过'), true)
  assert.equal(hasExtraStatusDetail('单行说明', '1. 单测通过'), true)

  // firstLine 与 plainText 行为保持一致
  assert.equal(firstLine('  ## 标题\n正文第二行'), '标题')
  assert.equal(plainText('[文档](https://example.com/very/long/url)'), '文档')
})

test('CommsDrawer：相同原文（含首尾空白差异）或空原文不显示「查看原文」，不同原文才显示', () => {
  assert.equal(hasDistinctRaw('已部署 eb0a506', ''), false)
  assert.equal(hasDistinctRaw('已部署 eb0a506', '   \n '), false)
  assert.equal(hasDistinctRaw('已部署 eb0a506', undefined), false)
  assert.equal(hasDistinctRaw('已部署 eb0a506', '已部署 eb0a506'), false)
  assert.equal(hasDistinctRaw('已部署 eb0a506', '  已部署 eb0a506\n'), false)
  assert.equal(hasDistinctRaw('已部署 eb0a506', 'PM「主调度」（claude:a） 留言：已部署 eb0a506'), true)
  assert.equal(hasDistinctRaw('R-434 已提交验收', 'R-434 已提交验收\n详见证据'), true)
})
