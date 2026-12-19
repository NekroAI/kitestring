import { useSyncExternalStore } from 'react'
import { computeRevealDelta, computeViewportGeometry, isEditableElement, sameGeometry, type KeyboardMode, type ViewportGeometry } from './geometry'

// 全局唯一视口管理器（Mobile V2 第二阶段）。
// 职责：
// 1. 统一采样 layout 尺寸、visualViewport、焦点状态与方向变化，每帧最多写一次 CSS 变量，跳过无变化帧。
// 2. 连续像素几何直接写入 CSS 变量（--mv-top / --mv-left / --mv-width / --mv-height / --mv-kb-inset 以及兼容变量），
//    键盘弹起与收起动画全过程逐像素连续跟随，零 100px 跳变，且绝不叠加 CSS transition。
// 3. 维护同一方向下的 maxLayoutHeight（区分 Android 软键盘缩高与手机横屏物理矮屏），供布局模式判定和输入区尺寸策略使用。
// 4. 绝不调用 window.scrollTo / window.scrollBy，绝不在 document 上挂载非被动 touchmove 监听。

export type ViewportState = {
  keyboardMode: KeyboardMode
  editing: boolean
  occluded: boolean
  zoomed: boolean
  // 当前可见区高度档位（离散到 24px 步进）与精确矮屏可见高度（<= 420px 时保留真实像素，避免矮屏输入区超界）
  heightBucket: number
  visibleHeight: number
  // 同一方向记录到的最大布局高度与当前布局宽度（用于稳定区分手机横屏与平板弹键盘）
  layoutWidth: number
  stableLayoutHeight: number
}

const initialW = () => (typeof window === 'undefined' ? 1024 : document.documentElement.clientWidth || window.innerWidth)
const initialH = () => (typeof window === 'undefined' ? 768 : document.documentElement.clientHeight || window.innerHeight)

const DEFAULT_STATE: ViewportState = {
  keyboardMode: '',
  editing: false,
  occluded: false,
  zoomed: false,
  heightBucket: 768,
  visibleHeight: 768,
  layoutWidth: 1024,
  stableLayoutHeight: 768,
}

let state: ViewportState = {
  ...DEFAULT_STATE,
  heightBucket: Math.round(initialH() / 24) * 24,
  visibleHeight: initialH(),
  layoutWidth: initialW(),
  stableLayoutHeight: initialH(),
}
const listeners = new Set<() => void>()

function setState(next: ViewportState) {
  if (
    state.keyboardMode === next.keyboardMode &&
    state.editing === next.editing &&
    state.occluded === next.occluded &&
    state.zoomed === next.zoomed &&
    state.heightBucket === next.heightBucket &&
    state.visibleHeight === next.visibleHeight &&
    state.layoutWidth === next.layoutWidth &&
    state.stableLayoutHeight === next.stableLayoutHeight
  ) {
    return
  }
  state = next
  listeners.forEach((fn) => fn())
}

export function subscribeViewportState(fn: () => void) {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}

export function getViewportState(): ViewportState {
  return state
}

export function useViewportState(): ViewportState {
  return useSyncExternalStore(subscribeViewportState, getViewportState, () => DEFAULT_STATE)
}

function activeEditable(): HTMLElement | null {
  const el = document.activeElement
  if (!(el instanceof HTMLElement)) return null
  return isEditableElement(el.tagName, (el as HTMLInputElement).type ?? '', el.isContentEditable) ? el : null
}

// 将聚焦的长表单输入项滚入当前正文滚动容器可见范围（仅最小距离，绝不滚 window 或跨多层祖先）
let cancelPendingReveal: (() => void) | null = null

export function revealFocusedField(el: HTMLElement) {
  cancelPendingReveal?.()
  let scroller: HTMLElement | null = null
  for (let p = el.parentElement; p && p !== document.body && p !== document.documentElement; p = p.parentElement) {
    if (p.hasAttribute('data-mobile-content') || p.hasAttribute('data-req-scroll')) {
      scroller = p
      break
    }
    const oy = getComputedStyle(p).overflowY
    if ((oy === 'auto' || oy === 'scroll') && p.scrollHeight > p.clientHeight + 1) {
      scroller = p
      break
    }
  }
  if (!scroller) return
  if (el.closest('[data-composer]') && !scroller.contains(el)) return

  let cancelled = false
  const abort = () => {
    cancelled = true
    cleanup()
  }
  const cleanup = () => {
    scroller?.removeEventListener('touchstart', abort)
    scroller?.removeEventListener('pointerdown', abort)
    scroller?.removeEventListener('wheel', abort)
    if (cancelPendingReveal === abort) cancelPendingReveal = null
  }
  cancelPendingReveal = abort
  scroller.addEventListener('touchstart', abort, { passive: true, once: true })
  scroller.addEventListener('pointerdown', abort, { passive: true, once: true })
  scroller.addEventListener('wheel', abort, { passive: true, once: true })

  requestAnimationFrame(() => {
    cleanup()
    if (cancelled || document.activeElement !== el || !scroller) return
    const vv = window.visualViewport
    const visTop = vv ? vv.offsetTop : 0
    const visBottom = visTop + (vv ? vv.height : window.innerHeight)
    const sr = scroller.getBoundingClientRect()
    const fr = el.getBoundingClientRect()
    const delta = computeRevealDelta(
      { top: fr.top, bottom: fr.bottom },
      { top: Math.max(visTop, sr.top), bottom: Math.min(visBottom, sr.bottom) },
      12,
    )
    if (delta !== 0) scroller.scrollTop += delta
  })
}

let refCount = 0
let teardownFn: (() => void) | null = null

// installViewportManager：幂等安装全局唯一视口管理器，兼容 React StrictMode 双挂载。
export function installViewportManager(root: HTMLElement = document.documentElement): () => void {
  refCount++
  if (teardownFn) {
    return () => {
      refCount = Math.max(0, refCount - 1)
      if (refCount === 0) {
        teardownFn?.()
        teardownFn = null
      }
    }
  }

  let lastOrientationW = root.clientWidth || window.innerWidth
  let maxLayoutH = root.clientHeight || window.innerHeight
  let lastGeom: ViewportGeometry | null = null
  let rafId = 0
  let blurGraceTimer = 0
  let graceEditing = false
  let pendingEditUntil = 0
  let pendingEditTimer = 0
  let caretSyncTimer = 0
  let composing = false

  // iOS Safari 软键盘高度变动（弹起/切中英文/收起候选栏）导致 fixed 容器重排后，WebKit 原生光标层可能滞留在旧坐标。
  // 避开 IME 合成期，在视口几何稳定后做一次零失焦、零净位移的轻量重排提示，迫使浏览器重新对齐光标位置。
  const scheduleCaretResync = () => {
    if (caretSyncTimer) window.clearTimeout(caretSyncTimer)
    caretSyncTimer = window.setTimeout(() => {
      caretSyncTimer = 0
      if (composing) return
      const el = activeEditable()
      if (!el) return
      const prevPad = el.style.paddingRight
      el.style.paddingRight = prevPad ? prevPad : '0.01px'
      void el.offsetHeight
      el.style.paddingRight = prevPad
      if (el instanceof HTMLTextAreaElement && el.scrollHeight > el.clientHeight) {
        const st = el.scrollTop
        el.scrollTop = st + 1
        el.scrollTop = st
      }
    }, 120)
  }

  const isEditableTarget = (target: EventTarget | null): boolean => {
    if (!(target instanceof Element)) return false
    const hit = target.closest('input, textarea, select, [contenteditable="true"], [data-mobile-input-shell], label')
    if (!hit) return false
    if (hit instanceof HTMLLabelElement) {
      const ctl = hit.control
      if (ctl instanceof HTMLElement) return isEditableElement(ctl.tagName, (ctl as HTMLInputElement).type ?? '', ctl.isContentEditable)
      return false
    }
    if (hit.hasAttribute('data-mobile-input-shell')) return true
    if (hit instanceof HTMLElement) return isEditableElement(hit.tagName, (hit as HTMLInputElement).type ?? '', hit.isContentEditable)
    return false
  }

  const apply = (geom: ViewportGeometry, editing: boolean, layoutW: number, stableH: number) => {
    const geomChanged = !sameGeometry(lastGeom, geom)
    const sizeOrPosChanged = !!lastGeom && (lastGeom.height !== geom.height || lastGeom.top !== geom.top)
    if (geomChanged) {
      lastGeom = geom
      root.style.setProperty('--mv-top', `${geom.top}px`)
      root.style.setProperty('--mv-left', `${geom.left}px`)
      root.style.setProperty('--mv-width', geom.width > 0 ? `${geom.width}px` : '100%')
      root.style.setProperty('--mv-height', geom.height > 0 ? `${geom.height}px` : '100dvh')
      root.style.setProperty('--mv-kb-inset', `${geom.keyboardInset}px`)

      // 兼容桌面 iPad 抽屉与访客页使用的局部 CSS 变量，不写背景色、不锁滚
      if (geom.keyboardMode === 'cover') {
        root.dataset.keyboard = 'cover'
        root.style.setProperty('--viewport-top', `${geom.top}px`)
        root.style.setProperty('--viewport-height', `${geom.height}px`)
        root.style.setProperty('--keyboard-inset', `${geom.keyboardInset}px`)
      } else if (geom.keyboardMode === 'resize') {
        root.dataset.keyboard = 'resize'
        root.style.removeProperty('--viewport-top')
        root.style.removeProperty('--viewport-height')
        root.style.removeProperty('--keyboard-inset')
      } else {
        delete root.dataset.keyboard
        root.style.removeProperty('--viewport-top')
        root.style.removeProperty('--viewport-height')
        root.style.removeProperty('--keyboard-inset')
      }
    }
    const rawH = geom.height || stableH
    const bucket = Math.round(rawH / 24) * 24
    // 矮视口（<= 420px，如横屏软键盘 195px / 小屏软键盘 310px）保留 4px 精度，避免向下取整或向上取整把输入区顶出屏外
    const visibleHeight = rawH <= 420 ? Math.floor(rawH / 4) * 4 : bucket
    if (sizeOrPosChanged && editing) scheduleCaretResync()
    setState({
      keyboardMode: geom.keyboardMode,
      editing,
      occluded: geom.occluded,
      zoomed: geom.zoomed,
      heightBucket: bucket,
      visibleHeight,
      layoutWidth: layoutW,
      stableLayoutHeight: stableH,
    })
  }

  const measureAndApply = () => {
    rafId = 0
    const vv = window.visualViewport
    const layoutW = root.clientWidth || window.innerWidth
    const layoutH = root.clientHeight || window.innerHeight
    if (Math.abs(layoutW - lastOrientationW) > 1) {
      lastOrientationW = layoutW
      maxLayoutH = layoutH
    } else {
      maxLayoutH = Math.max(maxLayoutH, layoutH)
    }
    const el = activeEditable()
    const editing = !!el || graceEditing
    const pendingEdit = !editing && performance.now() < pendingEditUntil
    const geom = computeViewportGeometry({
      layoutWidth: layoutW,
      layoutHeight: layoutH,
      maxLayoutHeight: maxLayoutH,
      vvWidth: vv?.width ?? layoutW,
      vvHeight: vv?.height ?? layoutH,
      vvTop: vv?.offsetTop ?? 0,
      vvLeft: vv?.offsetLeft ?? 0,
      scale: vv?.scale ?? 1,
      editing,
      pendingEdit,
      wasCover: lastGeom?.followingCover ?? false,
      hasVisualViewport: !!vv,
    })
    apply(geom, editing, layoutW, maxLayoutH)
    if (el && geom.occluded) revealFocusedField(el)
  }

  const schedule = () => {
    if (rafId) return
    rafId = requestAnimationFrame(measureAndApply)
  }

  const onPointerEditIntent = (e: Event) => {
    if (!isEditableTarget(e.target)) return
    pendingEditUntil = performance.now() + 650
    if (pendingEditTimer) window.clearTimeout(pendingEditTimer)
    pendingEditTimer = window.setTimeout(() => {
      pendingEditTimer = 0
      if (performance.now() >= pendingEditUntil) schedule()
    }, 680)
  }

  const onFocusIn = () => {
    if (blurGraceTimer) {
      window.clearTimeout(blurGraceTimer)
      blurGraceTimer = 0
    }
    pendingEditUntil = 0
    graceEditing = false
    schedule()
    const el = activeEditable()
    if (el) revealFocusedField(el)
  }

  const onFocusOut = () => {
    // 切换两个输入框时短暂失焦：合并 100ms 窗口，避免底栏与容器先闪现再缩回
    graceEditing = true
    if (blurGraceTimer) window.clearTimeout(blurGraceTimer)
    blurGraceTimer = window.setTimeout(() => {
      blurGraceTimer = 0
      graceEditing = false
      schedule()
    }, 100)
  }

  const onWake = () => {
    if (document.visibilityState === 'visible') schedule()
  }

  const onCompositionStart = () => {
    composing = true
  }
  const onCompositionEnd = () => {
    composing = false
  }

  const vv = window.visualViewport
  vv?.addEventListener('resize', schedule)
  vv?.addEventListener('scroll', schedule)
  window.addEventListener('resize', schedule)
  window.addEventListener('orientationchange', schedule)
  window.addEventListener('pageshow', schedule)
  document.addEventListener('visibilitychange', onWake)
  document.addEventListener('pointerdown', onPointerEditIntent, { passive: true, capture: true })
  document.addEventListener('touchstart', onPointerEditIntent, { passive: true, capture: true })
  document.addEventListener('focusin', onFocusIn)
  document.addEventListener('focusout', onFocusOut)
  document.addEventListener('compositionstart', onCompositionStart, true)
  document.addEventListener('compositionend', onCompositionEnd, true)

  // 立即同步写入首帧几何，避免挂载首帧闪动
  measureAndApply()

  teardownFn = () => {
    if (rafId) cancelAnimationFrame(rafId)
    if (blurGraceTimer) window.clearTimeout(blurGraceTimer)
    if (pendingEditTimer) window.clearTimeout(pendingEditTimer)
    if (caretSyncTimer) window.clearTimeout(caretSyncTimer)
    cancelPendingReveal?.()
    vv?.removeEventListener('resize', schedule)
    vv?.removeEventListener('scroll', schedule)
    window.removeEventListener('resize', schedule)
    window.removeEventListener('orientationchange', schedule)
    window.removeEventListener('pageshow', schedule)
    document.removeEventListener('visibilitychange', onWake)
    document.removeEventListener('pointerdown', onPointerEditIntent, true)
    document.removeEventListener('touchstart', onPointerEditIntent, true)
    document.removeEventListener('focusin', onFocusIn)
    document.removeEventListener('focusout', onFocusOut)
    document.removeEventListener('compositionstart', onCompositionStart, true)
    document.removeEventListener('compositionend', onCompositionEnd, true)
    delete root.dataset.keyboard
    for (const k of ['--mv-top', '--mv-left', '--mv-width', '--mv-height', '--mv-kb-inset', '--viewport-top', '--viewport-height', '--keyboard-inset']) {
      root.style.removeProperty(k)
    }
    lastGeom = null
    setState(DEFAULT_STATE)
  }

  return () => {
    refCount = Math.max(0, refCount - 1)
    if (refCount === 0) {
      teardownFn?.()
      teardownFn = null
    }
  }
}
