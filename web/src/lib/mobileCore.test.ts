import assert from 'node:assert/strict'
import { describe, it } from 'node:test'
import { computeRevealDelta, computeViewportGeometry, isEditableElement, sameGeometry } from '../mobile/viewport/geometry.ts'
import { computeRestoredScrollTop, pickAnchorFromBoxes, withinTolerance } from '../mobile/scroll/anchor.ts'
import { readColdStartRoute, sanitizeRestorablePath, saveLastSafeRoute } from '../mobile/navigation/state.ts'
import { computeComposerMaxHeight, shouldOfferFullscreenEdit } from '../mobile/composer/core.ts'
import { extractChunkUrl, withRetryParam } from './chunkUrl.ts'

describe('Mobile V2 视口与软键盘几何', () => {
  it('iOS 键盘覆盖模式（844 -> 480，上沿 0 / 120 / 364）：精准计算可见框与底部遮挡，不重复补偿', () => {
    for (const vvTop of [0, 120, 364]) {
      const g = computeViewportGeometry({
        layoutWidth: 390,
        layoutHeight: 844,
        maxLayoutHeight: 844,
        vvWidth: 390,
        vvHeight: 480,
        vvTop,
        vvLeft: 0,
        scale: 1,
        editing: true,
        hasVisualViewport: true,
      })
      assert.equal(g.keyboardMode, 'cover')
      assert.equal(g.occluded, true)
      assert.equal(g.top, vvTop)
      assert.equal(g.height, 480)
      assert.equal(g.keyboardInset, 844 - vvTop - 480)
      assert.equal(g.top + g.height + g.keyboardInset, 844)
    }
  })

  it('反序事件（视口先缩小、focusin 尚未到达）：仍按可见区准确放置，不滞后一轮', () => {
    const g = computeViewportGeometry({
      layoutWidth: 390,
      layoutHeight: 844,
      maxLayoutHeight: 844,
      vvWidth: 390,
      vvHeight: 480,
      vvTop: 0,
      vvLeft: 0,
      scale: 1,
      editing: false,
      hasVisualViewport: true,
    })
    assert.equal(g.keyboardMode, 'cover')
    assert.equal(g.height, 480)
    assert.equal(g.keyboardInset, 364)
  })

  it('Android resizes-content（浏览器已缩小布局视口）：不二次扣除键盘高度', () => {
    const g = computeViewportGeometry({
      layoutWidth: 390,
      layoutHeight: 480,
      maxLayoutHeight: 844,
      vvWidth: 390,
      vvHeight: 480,
      vvTop: 0,
      vvLeft: 0,
      scale: 1,
      editing: true,
      hasVisualViewport: true,
    })
    assert.equal(g.keyboardMode, 'resize')
    assert.equal(g.occluded, true)
    assert.equal(g.top, 0)
    assert.equal(g.height, 480)
    assert.equal(g.keyboardInset, 0)
  })

  it('外接键盘 / 浮动键盘（有焦点但无视口遮挡）：保留系统原生全高，不猜测固定键盘高度', () => {
    const g = computeViewportGeometry({
      layoutWidth: 390,
      layoutHeight: 844,
      maxLayoutHeight: 844,
      vvWidth: 390,
      vvHeight: 844,
      vvTop: 0,
      vvLeft: 0,
      scale: 1,
      editing: true,
      hasVisualViewport: true,
    })
    assert.equal(g.keyboardMode, '')
    assert.equal(g.occluded, false)
    assert.equal(g.height, 844)
    assert.equal(g.keyboardInset, 0)
  })

  it('用户双指缩放（scale > 1.01）：不误判为键盘，也不强行缩回界面', () => {
    const g = computeViewportGeometry({
      layoutWidth: 390,
      layoutHeight: 844,
      maxLayoutHeight: 844,
      vvWidth: 260,
      vvHeight: 500,
      vvTop: 80,
      vvLeft: 40,
      scale: 1.5,
      editing: false,
      hasVisualViewport: true,
    })
    assert.equal(g.zoomed, true)
    assert.equal(g.keyboardMode, '')
    assert.equal(g.occluded, false)
    assert.equal(g.height, 844)
    assert.equal(g.keyboardInset, 0)
  })

  it('sameGeometry 跳过相同帧；isEditableElement 精准区分文本与非文本控件', () => {
    const a = computeViewportGeometry({
      layoutWidth: 390,
      layoutHeight: 844,
      maxLayoutHeight: 844,
      vvWidth: 390,
      vvHeight: 844,
      vvTop: 0,
      vvLeft: 0,
      scale: 1,
      editing: false,
      hasVisualViewport: true,
    })
    assert.equal(sameGeometry(a, { ...a }), true)
    assert.equal(sameGeometry(a, { ...a, height: 480 }), false)
    assert.equal(isEditableElement('TEXTAREA', '', false), true)
    assert.equal(isEditableElement('INPUT', 'text', false), true)
    assert.equal(isEditableElement('INPUT', 'search', false), true)
    assert.equal(isEditableElement('INPUT', 'checkbox', false), false)
    assert.equal(isEditableElement('DIV', '', true), true)
    assert.equal(isEditableElement('BUTTON', '', false), false)
  })

  it('computeRevealDelta：可见时不滚动，越界时只滚最小必要距离', () => {
    assert.equal(computeRevealDelta({ top: 100, bottom: 144 }, { top: 48, bottom: 480 }), 0)
    assert.equal(computeRevealDelta({ top: 450, bottom: 500 }, { top: 48, bottom: 480 }, 12), 32)
    assert.equal(computeRevealDelta({ top: 20, bottom: 60 }, { top: 48, bottom: 480 }, 12), -40)
  })
})

describe('Mobile V2 阅读位置锚点恢复', () => {
  it('列表上方新增条目后按稳定条目 ID 恢复到原偏移（误差 <= 2px）', () => {
    const anchor = pickAnchorFromBoxes(
      [
        { id: 'R-15', top: -70, bottom: -6 },
        { id: 'R-16', top: 0, bottom: 64 },
        { id: 'R-17', top: 72, bottom: 136 },
        { id: 'R-18', top: 144, bottom: 208 },
      ],
      600,
      1040,
      'all::requirements::in_progress',
    )
    assert.equal(anchor.itemId, 'R-16')
    assert.equal(anchor.offsetFromTop, 0)
    assert.deepEqual(anchor.neighbors.slice(0, 3), ['R-17', 'R-15', 'R-18'])

    // 假设上面插入了一条高 80px 的新需求，此时 R-16 的相对 top 变成 +80
    const res = computeRestoredScrollTop({
      anchor,
      currentScrollTop: 1040,
      maxScrollTop: 2200,
      findItemTop: (id) => (id === 'R-16' ? 80 : null),
    })
    assert.equal(res.matchedId, 'R-16')
    assert.equal(res.usedFallback, false)
    assert.equal(res.targetTop, 1120)
    assert.equal(withinTolerance(res.targetTop, 1120, 2), true)
  })

  it('锚点条目被删除时回退到最近的仍存在邻项并夹紧边界', () => {
    const anchor = pickAnchorFromBoxes(
      [
        { id: 'R-16', top: 10, bottom: 74 },
        { id: 'R-17', top: 82, bottom: 146 },
      ],
      600,
      900,
      'all::requirements',
    )
    const res = computeRestoredScrollTop({
      anchor,
      currentScrollTop: 900,
      maxScrollTop: 1500,
      findItemTop: (id) => (id === 'R-17' ? 120 : null),
    })
    assert.equal(res.matchedId, 'R-17')
    assert.equal(res.usedFallback, false)
    assert.equal(res.targetTop, 1010)
  })
})

describe('Mobile V2 主屏冷启动安全恢复', () => {
  function memStorage(): Storage {
    const m = new Map<string, string>()
    return {
      get length() { return m.size },
      clear: () => m.clear(),
      getItem: (k) => m.get(k) ?? null,
      key: (i) => [...m.keys()][i] ?? null,
      removeItem: (k) => void m.delete(k),
      setItem: (k, v) => void m.set(k, v),
    }
  }

  it('过滤敏感路径与写操作参数，仅恢复安全工作上下文', () => {
    assert.equal(sanitizeRestorablePath('/secrets', ''), null)
    assert.equal(sanitizeRestorablePath('/login', ''), null)
    assert.equal(sanitizeRestorablePath('/s/abc123', ''), null)
    assert.equal(sanitizeRestorablePath('/all/requirements', '?new=1&status=review&token=xxx'), '/all/requirements?status=review')
  })

  it('仅在主屏独立模式且从根路径冷启动时恢复，显式 URL 与普通浏览器优先', () => {
    const st = memStorage()
    const t0 = 1_700_000_000_000
    saveLastSafeRoute('/all/requirements', '?r=R-17&new=1', t0, st)

    assert.equal(readColdStartRoute({ standalone: true, pathname: '/', search: '', now: t0 + 5000, storage: st }), '/all/requirements?r=R-17')
    assert.equal(readColdStartRoute({ standalone: false, pathname: '/', search: '', now: t0 + 5000, storage: st }), null)
    assert.equal(readColdStartRoute({ standalone: true, pathname: '/all/comms', search: '', now: t0 + 5000, storage: st }), null)
    assert.equal(readColdStartRoute({ standalone: true, pathname: '/', search: '?r=R-1', now: t0 + 5000, storage: st }), null)
    // 超过 24 小时过期
    assert.equal(readColdStartRoute({ standalone: true, pathname: '/', search: '', now: t0 + 25 * 3600_000, storage: st }), null)
  })
})

describe('Mobile V2 第二阶段基础修复回归', () => {
  it('3.1 键盘连续动画帧（844→810→770→745→744→720→650→480 及反向收起）：零 100px 跳变，且不误判 Safari 地址栏', () => {
    const seq = [844, 810, 770, 745, 744, 720, 650, 480]
    let wasCover = false
    let prevH = 844
    for (let i = 0; i < seq.length; i++) {
      const h = seq[i]
      const g = computeViewportGeometry({
        layoutWidth: 390,
        layoutHeight: 844,
        maxLayoutHeight: 844,
        vvWidth: 390,
        vvHeight: h,
        vvTop: 0,
        vvLeft: 0,
        scale: 1,
        editing: true,
        wasCover,
        hasVisualViewport: true,
      })
      assert.equal(g.height, h, `展开帧 vvHeight=${h} 必须 1:1 连续`)
      if (i > 0) {
        const expectedDelta = Math.abs(seq[i] - seq[i - 1])
        assert.equal(Math.abs(g.height - prevH), expectedDelta)
      }
      prevH = g.height
      wasCover = g.followingCover
    }

    // 收起过程（即使 focusout 先到达、editing 变 false，仍凭 wasCover 逐帧平滑回升至 844）
    const rev = [480, 650, 720, 744, 745, 770, 810, 844]
    for (const h of rev) {
      const g = computeViewportGeometry({
        layoutWidth: 390,
        layoutHeight: 844,
        maxLayoutHeight: 844,
        vvWidth: 390,
        vvHeight: h,
        vvTop: 0,
        vvLeft: 0,
        scale: 1,
        editing: false,
        wasCover,
        hasVisualViewport: true,
      })
      assert.equal(g.height, h, `收起帧 vvHeight=${h} 必须连续回升`)
      wasCover = g.followingCover
    }
    assert.equal(wasCover, false)

    // 非编辑态且非收起过渡中的 Safari 地址栏微动（差值 44px < 100px，vvTop=0）：不误触发 cover
    const safariBar = computeViewportGeometry({
      layoutWidth: 390,
      layoutHeight: 844,
      maxLayoutHeight: 844,
      vvWidth: 390,
      vvHeight: 800,
      vvTop: 0,
      vvLeft: 0,
      scale: 1,
      editing: false,
      pendingEdit: false,
      wasCover: false,
      hasVisualViewport: true,
    })
    assert.equal(safariBar.height, 844)
    assert.equal(safariBar.keyboardMode, '')

    // 反序事件边界：指针已落在输入框（pendingEdit=true）但 focusin 晚于 visualViewport.resize 到达
    let revWasCover = false
    for (const h of [844, 810, 770, 745, 744, 480]) {
      const g = computeViewportGeometry({
        layoutWidth: 390,
        layoutHeight: 844,
        maxLayoutHeight: 844,
        vvWidth: 390,
        vvHeight: h,
        vvTop: 0,
        vvLeft: 0,
        scale: 1,
        editing: false,
        pendingEdit: true,
        wasCover: revWasCover,
        hasVisualViewport: true,
      })
      assert.equal(g.height, h, `反序待聚焦帧 vvHeight=${h} 必须从首帧连续跟随，零跳变`)
      revWasCover = g.followingCover
    }
  })

  it('3.2 自适应输入区高度策略：竖屏、小屏 310px、横屏 195px、多附件与长文工具条均保留正文可读空间', () => {
    const portraitNoKb = computeComposerMaxHeight({ viewportHeight: 844, hasActionRow: true })
    const portraitKb = computeComposerMaxHeight({ viewportHeight: 480, hasActionRow: true })
    const portraitKbAttach = computeComposerMaxHeight({ viewportHeight: 480, hasActionRow: true, hasAttachments: true })
    const small310Long = computeComposerMaxHeight({ viewportHeight: 310, headerReserve: 46, hasToolsBar: true, compact: true })
    const landscape195Long = computeComposerMaxHeight({ viewportHeight: 195, headerReserve: 42, hasToolsBar: true, compact: true })
    const landscape195Attach = computeComposerMaxHeight({ viewportHeight: 195, headerReserve: 42, hasToolsBar: true, hasAttachments: true, compact: true })

    assert.ok(portraitNoKb <= 184 && portraitNoKb >= 120)
    assert.ok(portraitKb + 56 + 28 + 52 < 480 - 80, '竖屏开键盘审批区+顶栏后正文仍保留充足可见高度')
    assert.ok(portraitKbAttach < portraitKb, '多附件存在时自动收敛文本框最大高度')
    assert.ok(small310Long + 46 + 38 + 26 <= 310 - 54, `小屏 310px 长文工具条下正文应留足可读高度，实际 maxH=${small310Long}`)
    assert.ok(landscape195Long >= 36 && landscape195Long + 42 + 32 + 14 <= 195 - 36, `横屏 195px 长文工具条下正文与发送按钮必须全部可见，实际 maxH=${landscape195Long}`)
    assert.ok(landscape195Attach >= 36 && landscape195Attach <= landscape195Long, '横屏带附件时进一步收敛文本框高度')

    assert.equal(shouldOfferFullscreenEdit('短评'), false)
    assert.equal(shouldOfferFullscreenEdit('1\n2\n3\n4'), true)
    assert.equal(shouldOfferFullscreenEdit('一'.repeat(100)), true)
  })

  it('3.7 动态分包 URL 提取与递增 ?retry=N 构造', () => {
    const fakeLoader = Function('return () => import("./Requirements-ySfhNdxs.js")')() as () => Promise<unknown>
    const url = extractChunkUrl(fakeLoader, 'https://example.com/assets/index-abc.js')
    assert.equal(url, 'https://example.com/assets/Requirements-ySfhNdxs.js')
    assert.equal(withRetryParam(url!, 2), 'https://example.com/assets/Requirements-ySfhNdxs.js?retry=2')
  })
})
