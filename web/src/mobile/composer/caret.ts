// 计算并仅在 textarea 内部把指定字符光标滚入可见区域，绝不滚动页面背景文档。
// 同时覆盖文本末尾、开头以及长文本中间选区（含中英文混排自动折行）。

const MIRROR_PROPS = [
  'boxSizing',
  'width',
  'paddingTop',
  'paddingRight',
  'paddingBottom',
  'paddingLeft',
  'borderTopWidth',
  'borderRightWidth',
  'borderBottomWidth',
  'borderLeftWidth',
  'fontFamily',
  'fontSize',
  'fontWeight',
  'fontStyle',
  'letterSpacing',
  'lineHeight',
  'textIndent',
  'textTransform',
  'wordBreak',
  'overflowWrap',
  'tabSize',
] as const

export function measureCaretY(ta: HTMLTextAreaElement, pos: number): { top: number; height: number } {
  const cs = getComputedStyle(ta)
  const lhRaw = parseFloat(cs.lineHeight)
  const fsRaw = parseFloat(cs.fontSize) || 16
  const lineH = Number.isFinite(lhRaw) ? lhRaw : Math.round(fsRaw * 1.5)
  const clamped = Math.max(0, Math.min(ta.value.length, pos))

  if (clamped === 0) {
    const padTop = parseFloat(cs.paddingTop) || 0
    return { top: padTop, height: lineH }
  }
  if (clamped >= ta.value.length) {
    const padBottom = parseFloat(cs.paddingBottom) || 0
    return { top: Math.max(0, ta.scrollHeight - padBottom - lineH), height: lineH }
  }

  const mirror = document.createElement('div')
  mirror.setAttribute('aria-hidden', 'true')
  const st = mirror.style
  st.position = 'fixed'
  st.top = '-99999px'
  st.left = '-99999px'
  st.visibility = 'hidden'
  st.pointerEvents = 'none'
  st.whiteSpace = 'pre-wrap'
  st.overflowWrap = 'break-word'
  st.overflow = 'hidden'
  for (const prop of MIRROR_PROPS) {
    st[prop] = cs[prop]
  }
  // 使用 clientWidth 精确匹配真实内容排版宽度（排除滚动条占位差异）
  if (ta.clientWidth > 0) {
    st.width = `${ta.clientWidth}px`
    st.boxSizing = 'border-box'
    st.borderLeftWidth = '0px'
    st.borderRightWidth = '0px'
  }

  mirror.textContent = ta.value.slice(0, clamped)
  const marker = document.createElement('span')
  marker.textContent = '\u200b'
  mirror.appendChild(marker)
  document.body.appendChild(mirror)
  const top = marker.offsetTop
  const height = marker.offsetHeight || lineH
  mirror.remove()
  return { top, height }
}

export function scrollTextareaCaretIntoView(ta: HTMLTextAreaElement, caretPos: number): void {
  if (!ta.isConnected || ta.clientHeight <= 0) return
  const maxScroll = Math.max(0, ta.scrollHeight - ta.clientHeight)
  if (maxScroll <= 1) {
    if (ta.scrollTop !== 0) ta.scrollTop = 0
    return
  }

  const clamped = Math.max(0, Math.min(ta.value.length, caretPos))
  if (clamped <= 0) {
    ta.scrollTop = 0
    return
  }
  if (clamped >= ta.value.length) {
    ta.scrollTop = maxScroll
    return
  }

  const { top, height } = measureCaretY(ta, clamped)
  const bottom = top + height
  const pad = Math.min(24, Math.round(ta.clientHeight * 0.12))
  const visTop = ta.scrollTop + pad
  const visBottom = ta.scrollTop + ta.clientHeight - pad
  if (top >= visTop && bottom <= visBottom) return

  // 将插入点平滑放在可见区中下部，便于继续阅读上下文并输入
  const target = top - Math.round(ta.clientHeight * 0.45)
  ta.scrollTop = Math.max(0, Math.min(maxScroll, target))
}
