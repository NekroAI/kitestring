import { test } from 'node:test'
import assert from 'node:assert/strict'
import { assetChromeMode, peekBack, peekKind, peekOpen, peekPush, resolveAssetLinkOpen } from './peek.ts'

test('peekKind 正确将 A-x 路由到 asset 而非 dec，且排除凭据 S-x', () => {
  assert.equal(peekKind('A-15'), 'asset')
  assert.equal(peekKind('R-699'), 'req')
  assert.equal(peekKind('P-3'), 'plan')
  assert.equal(peekKind('D-13871'), 'dec')
  assert.equal(peekKind('S-1'), null)
  assert.equal(peekKind('invalid'), null)
})

test('RefPeek 栈管理：打开素材、压入关联变体/所属/取代/文档内链并返回上一级', () => {
  // 从决策 D-10 打开 A-1
  let stack = peekOpen([], 'D-10', 'A-1')
  assert.deepEqual(stack, ['A-1'])

  // 再次点击当前唯一打开的 A-1 收起
  assert.deepEqual(peekOpen(stack, 'D-10', 'A-1'), [])

  // 点击主对象自身不打开
  assert.deepEqual(peekOpen([], 'D-10', 'D-10'), [])

  // 预览纸内点变体 A-2 -> 压入栈顶
  stack = peekPush(stack, 'D-10', 'A-2')
  assert.deepEqual(stack, ['A-1', 'A-2'])

  // 重复点击当前栈顶 A-2 不重复入栈
  stack = peekPush(stack, 'D-10', 'A-2')
  assert.deepEqual(stack, ['A-1', 'A-2'])

  // 再点文档内链 A-3 -> 继续入栈
  stack = peekPush(stack, 'D-10', 'A-3')
  assert.deepEqual(stack, ['A-1', 'A-2', 'A-3'])

  // 依次返回上一级
  stack = peekBack(stack)
  assert.deepEqual(stack, ['A-1', 'A-2'])
  stack = peekBack(stack)
  assert.deepEqual(stack, ['A-1'])
  stack = peekBack(stack)
  assert.deepEqual(stack, [])
})

test('resolveAssetLinkOpen 在预览纸内优先压栈且不污染主页面 URL', () => {
  const peeked: string[] = []
  const naved: string[] = []
  const urled: string[] = []

  // 1. 预览纸内：走 peek，绝不写 URL
  const r1 = resolveAssetLinkOpen({
    code: 'A-20',
    peek: (c) => peeked.push(c),
    navOpen: (c) => naved.push(c),
    urlOpen: (c) => urled.push(c),
  })
  assert.equal(r1, 'peek')
  assert.deepEqual(peeked, ['A-20'])
  assert.deepEqual(naved, [])
  assert.deepEqual(urled, [])

  // 2. 讨论页素材抽屉等自定义 AssetNav：走 navOpen，不写 URL
  const r2 = resolveAssetLinkOpen({
    code: 'A-21',
    peek: null,
    navOpen: (c) => naved.push(c),
    urlOpen: (c) => urled.push(c),
  })
  assert.equal(r2, 'nav')
  assert.deepEqual(naved, ['A-21'])
  assert.deepEqual(urled, [])

  // 3. 无预览纸也无自定义导航时（兜底）：走 URL
  const r3 = resolveAssetLinkOpen({
    code: 'A-22',
    peek: null,
    navOpen: null,
    urlOpen: (c) => urled.push(c),
  })
  assert.equal(r3, 'url')
  assert.deepEqual(urled, ['A-22'])
})

test('assetChromeMode 在预览纸模式下不渲染重复关闭/返回按钮与底部审核/删除条', () => {
  // 二级预览纸模式
  const peekMode = assetChromeMode({ layout: 'drawer', peek: true })
  assert.equal(peekMode.showHeaderBack, false)
  assert.equal(peekMode.showHeaderClose, false)
  assert.equal(peekMode.showFooter, false)
  assert.equal(peekMode.showDelete, false)
  assert.equal(peekMode.fullscreenDetailOnly, true)

  // 资源库抽屉/右侧分栏模式（保持完整功能）
  const drawerMode = assetChromeMode({ layout: 'drawer', peek: false })
  assert.equal(drawerMode.showHeaderBack, true)
  assert.equal(drawerMode.showHeaderClose, true)
  assert.equal(drawerMode.showFooter, true)
  assert.equal(drawerMode.showDelete, true)
  assert.equal(drawerMode.fullscreenDetailOnly, false)

  // 审片舞台模式
  const stageMode = assetChromeMode({ layout: 'stage', peek: false })
  assert.equal(stageMode.showHeaderBack, false)
  assert.equal(stageMode.showHeaderClose, false)
  assert.equal(stageMode.showFooter, true)
  assert.equal(stageMode.showDelete, true)
})
