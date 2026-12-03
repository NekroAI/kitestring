// 屏幕键盘弹起时在 <html> 上标 data-keyboard（R-510），手机上打字时把底部导航胶囊收起来，让出键盘上方的空间。
// 判定照搬 nekro-nxt apps/web/src/keyboard-viewport.ts（同为 AGPL-3.0，NekroAI）：
// iOS 弹键盘只缩小 visual viewport、不缩布局视口；Android 缩布局视口。两者取大，超过 120px 才算键盘（浏览器工具栏、双指缩放不算）。
// 纸鸢只取标记，不像 nekro-nxt 那样跟着键盘重排外壳，也不把文档滚回顶部：纸鸢的页面靠文档滚动，键盘下的排版交给 iOS 原生处理（R-72）。

export const KEYBOARD_MIN_HEIGHT = 120

const NOT_TEXT = ['checkbox', 'radio', 'range', 'file', 'color', 'button', 'submit', 'reset']

// editingKind：聚焦的元素是不是会弹键盘的输入框（传 tagName / type / contentEditable，便于单测）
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

export function installKeyboardFlag(root: HTMLElement = document.documentElement): () => void {
  const vv = window.visualViewport
  const touch = window.matchMedia?.('(pointer: coarse)')
  let width = window.innerWidth
  let full = window.innerHeight
  const update = () => {
    if (window.innerWidth !== width) {
      width = window.innerWidth // 转屏后重新量
      full = window.innerHeight
    }
    full = Math.max(full, window.innerHeight)
    const el = document.activeElement
    const editing = el instanceof HTMLElement && isTextField(el.tagName, (el as HTMLInputElement).type ?? '', el.isContentEditable)
    const open = keyboardOpen({ coarse: !!touch?.matches, editing, covered: vv ? root.clientHeight - vv.height : 0, resized: full - window.innerHeight, scale: vv?.scale ?? 1 })
    if (open) root.dataset.keyboard = 'open'
    else delete root.dataset.keyboard
  }
  // 焦点先动，键盘随后才弹起 / 收起；视口事件报的才是最终尺寸
  const settle = () => requestAnimationFrame(update)
  vv?.addEventListener('resize', update)
  window.addEventListener('resize', update)
  document.addEventListener('focusin', settle)
  document.addEventListener('focusout', settle)
  update()
  return () => {
    vv?.removeEventListener('resize', update)
    window.removeEventListener('resize', update)
    document.removeEventListener('focusin', settle)
    document.removeEventListener('focusout', settle)
    delete root.dataset.keyboard
  }
}
