// 屏幕键盘（R-510，R-531，R-543）：键盘弹起时在 <html> 上标 data-keyboard（cover / resize，见 keyboardMode），并写出键盘之外看得见的那块区域，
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

// keyboardMode：写在 <html data-keyboard> 上的值（R-543）。cover = iOS，键盘盖在布局视口上（有 keyboardBox）；
// resize = Android，布局视口缩到键盘上沿；'' = 没弹键盘。手机底部导航只在 resize 时藏起来（index.css），两种都不改排版。
export type KeyboardMode = '' | 'cover' | 'resize'
export function keyboardMode(open: boolean, box: ViewportBox | null): KeyboardMode {
  if (!open) return ''
  return box ? 'cover' : 'resize'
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

// ---------- 键盘弹着时的滚动穿透（R-539）----------
// iOS 键盘弹起后布局视口比 visual viewport 高，手指在输入区里滑，滑不动的部分会去平移 visual viewport、滚背后的文档：
// 全屏页跟着 visual viewport 重排，一帧帧追着跑，看起来就是上层来回抽搐、底下的列表在滚。
// Radix 弹层自带的滚动锁（react-remove-scroll）在输入框里有选区时一律放行（为了 iOS 拖选文字），打字时正好失效。
// 所以键盘弹着、焦点在弹层里时，另挂一个 touchmove：手指下从目标到弹层根，有能朝这个方向继续滚的区域（含多行输入框）才放行，
// 否则 preventDefault——只滚输入区或上层页面，底层和 visual viewport 都不动。键盘收起就摘掉（R-531：平时不在 document 上挂非被动 touchmove）。

export type ScrollBox = { top: number; height: number; client: number; scrollable: boolean }

// blocksTouch：这一下纵向滑动（dy > 0 手指往下 = 内容往上翻）要不要拦。chain 是从手指下的元素到弹层根的各级；inside = 手指在弹层里。
export function blocksTouch(chain: ScrollBox[], dx: number, dy: number, inside: boolean): boolean {
  if (!inside) return true
  if (Math.abs(dy) < 0.5 || Math.abs(dx) > Math.abs(dy)) return false // 横滑交给翻页、拖动等手势
  for (const b of chain) {
    if (!b.scrollable || b.height <= b.client + 1) continue
    if (dy > 0 ? b.top > 0.5 : b.top + b.client < b.height - 0.5) return false
  }
  return true
}

// 浮在弹层上的菜单、下拉列表也算「里面」
const LAYER = '[role="dialog"], [data-kb], [role="menu"], [role="listbox"], [data-radix-popper-content-wrapper]'

function scrollChain(target: Element, stop: Element): ScrollBox[] {
  const out: ScrollBox[] = []
  for (let p: Element | null = target; p; p = p.parentElement) {
    const oy = getComputedStyle(p).overflowY
    out.push({ top: p.scrollTop, height: p.scrollHeight, client: p.clientHeight, scrollable: p.tagName === 'TEXTAREA' || oy === 'auto' || oy === 'scroll' })
    if (p === stop) break
  }
  return out
}

// installTouchGuard：键盘弹着、焦点在弹层里时挂上；返回摘掉的函数
function installTouchGuard(): () => void {
  let x = 0
  let y = 0
  const start = (e: TouchEvent) => {
    x = e.touches[0]?.clientX ?? 0
    y = e.touches[0]?.clientY ?? 0
  }
  const move = (e: TouchEvent) => {
    if (!e.cancelable) return // 已经在滚（iOS 滚动开始后 touchmove 不可取消），交给 overscroll-behavior
    const t = e.touches[0]
    if (!t) return
    if (e.touches.length > 1) return e.preventDefault()
    const dx = t.clientX - x
    const dy = t.clientY - y
    x = t.clientX
    y = t.clientY
    const target = e.target instanceof Element ? e.target : null
    // 手指按在输入框里：多半是拖选文字、移动光标（长按放大镜），一律放行，不拿滚动穿透去换拖选（R-539 返工）
    if (target?.closest('textarea, input, [contenteditable="true"], [contenteditable=""]')) return
    const layer = target?.closest(LAYER) ?? null
    // 弹层叠着弹层时，手指所在的那一层就是根；不在任何弹层里（背后的页面、遮罩之外）一律拦
    if (blocksTouch(target && layer ? scrollChain(target, layer) : [], dx, dy, !!layer)) e.preventDefault()
  }
  document.addEventListener('touchstart', start, { passive: true, capture: true })
  document.addEventListener('touchmove', move, { passive: false, capture: true })
  return () => {
    document.removeEventListener('touchstart', start, { capture: true })
    document.removeEventListener('touchmove', move, { capture: true })
  }
}

// ---------- 键盘上方的缺口（R-539 返工，R-540）----------
// 全屏页原来缩成 visual viewport 那么高：它下沿到键盘之间、iOS 输入辅助条（iOS 26 是半透明浮动胶囊）后面露出的是布局视口底部，
// 也就是背后另一页的列表。R-539 第一版在打字时把背后整页藏起、html 底色铺满：真机上辅助条上方多出一块平底，验收页内容超高时
// 附言框还被全屏页下沿裁掉半截，看着像被这块平底硬切（用户退回；超高另由 R-540 的顶部建议收起解决）。
// 现在从根上不留缺口：键盘弹着时全屏页照旧铺满整个布局视口（index.css 的 [data-kb='fill']），只用上下内边距把内容挤进可见区：
// 上内边距 = visual viewport 的上沿，下内边距 = 键盘挡住的高度。辅助条和键盘后面是全屏页自己的底，没有另外叠的层，
// 背后的页面也一直被全屏页盖着，平移时晚一帧也不会闪出来。全屏页本身透明（底色画在里层）时，把里层的底色借到外层内边距上。

const clear = (c: string) => !c || c === 'transparent' || /rgba\([^)]*,\s*0\)$/.test(c)
function surfaceOf(el: HTMLElement): string {
  for (let p: Element | null = el, i = 0; p && i < 3; p = p.firstElementChild, i++) {
    const c = getComputedStyle(p).backgroundColor
    if (!clear(c)) return c
  }
  return ''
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
  let unguard: (() => void) | null = null
  // 键盘弹着时借了底色的全屏页（外层透明、底色在里层的那种），收起时还原
  let painted: HTMLElement[] = []
  const paint = (on: boolean) => {
    for (const el of painted) el.style.removeProperty('background-color')
    painted = []
    if (!on) return
    for (const el of document.querySelectorAll<HTMLElement>('[data-kb="fill"]')) {
      if (!clear(getComputedStyle(el).backgroundColor)) continue
      const c = surfaceOf(el)
      if (!c) continue
      el.style.backgroundColor = c
      painted.push(el)
    }
  }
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
    // 焦点在弹层（全屏页、抽屉、底部弹层、对话框）里时拦滚动穿透（R-539）
    const layer = open && el ? el.closest('[role="dialog"], [data-kb]') : null
    if (layer && !unguard) unguard = installTouchGuard()
    else if (!layer && unguard) {
      unguard()
      unguard = null
    }
    const mode = keyboardMode(open, box)
    const key = open ? `${mode},${box?.top},${box?.height},${box?.inset}` : ''
    if (key === last) return
    last = key
    if (mode) root.dataset.keyboard = mode
    else delete root.dataset.keyboard
    paint(!!box)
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
    unguard?.()
    unguard = null
    paint(false)
    delete root.dataset.keyboard
    root.style.removeProperty('--viewport-top')
    root.style.removeProperty('--viewport-height')
    root.style.removeProperty('--keyboard-inset')
  }
}
