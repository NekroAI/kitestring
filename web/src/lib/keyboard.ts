// 屏幕键盘（R-510，R-531）：键盘弹起时在 <html> 上标 data-keyboard，并写出键盘之外看得见的那块区域，
// 固定定位的全屏页、抽屉、底部弹层、对话框照着它排（index.css 的 [data-kb]），输入框始终完整露在键盘上方；收起后变量撤掉，排版复原。
// 做法照搬 nekro-nxt apps/web/src/keyboard-viewport.ts（同为 AGPL-3.0，NekroAI）并按纸鸢调整：
// - iOS（Safari 与主屏应用）弹键盘不缩布局视口，只缩小并平移 visual viewport：固定元素仍按整屏排，底部的输入框落在键盘后面。
//   这里把 visual viewport 的上沿和高度写成 --viewport-top / --viewport-height，键盘挡住的高度写成 --keyboard-inset。
// - Android（index.html 的 interactive-widget=resizes-content）键盘直接缩小布局视口，固定元素本来就停在键盘上方，只需要标记。
// - 两者取大，超过 120px 才算键盘：浏览器工具栏伸缩、双指缩放都不算。
// 纸鸢的页面靠文档滚动（nekro-nxt 的文档不滚），所以不在每次变化时把文档滚回顶部；只在全屏页 / 抽屉里打字、iOS 把背后的文档
// 顶走了时，键盘收起后滚回原处。R-72 当时没有跟着 visual viewport 重排，抽屉里的回复框被键盘挡住（R-531 真机反馈）。

export const KEYBOARD_MIN_HEIGHT = 120

const NOT_TEXT = ['checkbox', 'radio', 'range', 'file', 'color', 'button', 'submit', 'reset', 'image', 'hidden']

// isTextField：聚焦的元素是不是会弹键盘的输入框（传 tagName / type / contentEditable，便于单测）
export function isTextField(tag: string, type: string, editable: boolean): boolean {
  if (editable) return true
  const t = tag.toUpperCase()
  if (t === 'TEXTAREA') return true
  return t === 'INPUT' && !NOT_TEXT.includes(type.toLowerCase())
}

// keyboardOpen：covered = 布局视口高 - visual viewport 高（iOS）；resized = 本方向最高的窗口高 - 现在的窗口高（Android）
export function keyboardOpen(o: { coarse: boolean; editing: boolean; covered: number; resized: number; scale: number }): boolean {
  if (!o.coarse || !o.editing) return false
  const covered = o.scale < 1.01 ? o.covered : 0 // 双指缩放时 visual viewport 也会变小，不算
  return Math.max(covered, o.resized) >= KEYBOARD_MIN_HEIGHT
}

export type ViewportBox = { top: number; height: number; inset: number }

// keyboardBox：键盘弹起时看得见的那块（布局视口坐标）：top = visual viewport 的上沿，height = 它的高，inset = 键盘挡住的底部高度。
// 只有 iOS 那种「布局视口不缩、visual viewport 缩」才返回；Android 缩布局视口时返回 null（固定元素已经在键盘上方）。
export function keyboardBox(o: { open: boolean; layoutHeight: number; vvHeight: number; vvTop: number; scale: number }): ViewportBox | null {
  if (!o.open || o.scale >= 1.01) return null
  if (o.layoutHeight - o.vvHeight < KEYBOARD_MIN_HEIGHT) return null
  const top = Math.max(0, Math.round(o.vvTop))
  const height = Math.round(o.vvHeight)
  return { top, height, inset: Math.max(0, Math.round(o.layoutHeight - o.vvTop - o.vvHeight)) }
}

// revealDelta：输入框 [top, bottom] 要露在可见区 [top, bottom] 里（各留 margin），所在滚动区该滚多少（正数往下滚，0 不用滚）。
// 框比可见区还高时让下沿露出来：打字的位置多在末尾。
export function revealDelta(field: { top: number; bottom: number }, vis: { top: number; bottom: number }, margin = 12): number {
  const lo = vis.top + margin
  const hi = vis.bottom - margin
  if (hi <= lo) return 0
  if (field.bottom > hi) return Math.round(field.bottom - hi)
  if (field.top < lo) return Math.round(field.top - lo)
  return 0
}

const editingNow = () => {
  const el = document.activeElement
  return el instanceof HTMLElement && isTextField(el.tagName, (el as HTMLInputElement).type ?? '', el.isContentEditable) ? el : null
}

// revealField：把聚焦的输入框滚进键盘上方的可见区。只滚它所在的内部滚动区（全屏页、抽屉、编辑页的内容区），
// 文档本身的滚动交给浏览器（iOS 自己会把文档里的输入框滚上来，两边都滚会跳）。
export function revealField(el: HTMLElement) {
  const vv = window.visualViewport
  const vTop = vv ? vv.offsetTop : 0
  const vBottom = vTop + (vv ? vv.height : window.innerHeight)
  for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
    const oy = getComputedStyle(p).overflowY
    if ((oy !== 'auto' && oy !== 'scroll') || p.scrollHeight <= p.clientHeight + 1) continue
    const pr = p.getBoundingClientRect()
    const r = el.getBoundingClientRect()
    const d = revealDelta({ top: r.top, bottom: r.bottom }, { top: Math.max(vTop, pr.top), bottom: Math.min(vBottom, pr.bottom) })
    if (d) p.scrollTop += d
  }
}

export function installKeyboardFlag(root: HTMLElement = document.documentElement): () => void {
  const vv = window.visualViewport
  const touch = window.matchMedia?.('(pointer: coarse)')
  let width = window.innerWidth
  let full = window.innerHeight
  let last = ''
  // 在全屏页 / 抽屉里打字时 iOS 可能把背后的文档顶走：记下聚焦前的位置，键盘收起后滚回去
  let saved: number | null = null
  let opened = false
  const update = () => {
    if (window.innerWidth !== width) {
      width = window.innerWidth // 转屏后重新量
      full = window.innerHeight
    }
    full = Math.max(full, window.innerHeight)
    const el = editingNow()
    const layoutHeight = root.clientHeight
    const scale = vv?.scale ?? 1
    const open = keyboardOpen({ coarse: !!touch?.matches, editing: !!el, covered: vv ? layoutHeight - vv.height : 0, resized: full - window.innerHeight, scale })
    const box = vv ? keyboardBox({ open, layoutHeight, vvHeight: vv.height, vvTop: vv.offsetTop, scale }) : null
    const key = open ? `${box?.top},${box?.height},${box?.inset}` : ''
    if (key === last) return
    last = key
    if (open) root.dataset.keyboard = 'open'
    else delete root.dataset.keyboard
    if (box) {
      root.style.setProperty('--viewport-top', `${box.top}px`)
      root.style.setProperty('--viewport-height', `${box.height}px`)
      root.style.setProperty('--keyboard-inset', `${box.inset}px`)
    } else {
      root.style.removeProperty('--viewport-top')
      root.style.removeProperty('--viewport-height')
      root.style.removeProperty('--keyboard-inset')
    }
    if (open) opened = true
    else if (saved !== null) {
      if (opened && Math.abs(window.scrollY - saved) > 1) window.scrollTo(0, saved)
      saved = null
      opened = false
    }
    // 外壳按新的高度排好之后（下一帧）再把输入框滚进可见区
    if (open && el) requestAnimationFrame(() => document.activeElement === el && revealField(el))
  }
  // 焦点先动，键盘随后才弹起 / 收起；视口事件报的才是最终尺寸
  const settle = () => requestAnimationFrame(update)
  const onFocusIn = (e: FocusEvent) => {
    const t = e.target
    if (saved === null && t instanceof HTMLElement && t.closest('[role="dialog"], [data-kb]')) saved = window.scrollY
    settle()
    // 键盘已经弹着、焦点换到另一个框：尺寸不变，也要把新框滚进可见区
    requestAnimationFrame(() => {
      const el = root.dataset.keyboard ? editingNow() : null
      if (el) revealField(el)
    })
  }
  vv?.addEventListener('resize', update)
  vv?.addEventListener('scroll', update)
  window.addEventListener('resize', update)
  document.addEventListener('focusin', onFocusIn)
  document.addEventListener('focusout', settle)
  update()
  return () => {
    vv?.removeEventListener('resize', update)
    vv?.removeEventListener('scroll', update)
    window.removeEventListener('resize', update)
    document.removeEventListener('focusin', onFocusIn)
    document.removeEventListener('focusout', settle)
    delete root.dataset.keyboard
    root.style.removeProperty('--viewport-top')
    root.style.removeProperty('--viewport-height')
    root.style.removeProperty('--keyboard-inset')
  }
}
