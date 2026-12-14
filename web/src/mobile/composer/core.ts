// 移动端统一输入区尺寸策略纯函数（第 3.2 / 5.5 节）

export type ComposerSizingOpts = {
  viewportHeight: number
  hasAttachments?: boolean
  hasActionRow?: boolean
  compact?: boolean
}

export function computeComposerMaxHeight(opts: ComposerSizingOpts): number {
  const vh = Math.max(160, Math.round(opts.viewportHeight || 768))
  const headerReserve = vh <= 280 ? 40 : 52
  const minBodyReserve = vh <= 280 ? Math.round(vh * 0.24) : Math.min(144, Math.round(vh * 0.28))
  const actionReserve = opts.hasActionRow ? (vh <= 280 ? 46 : 56) : 14
  const attachReserve = opts.hasAttachments ? 62 : 0
  const paddingReserve = vh <= 280 ? 18 : 28

  const avail = vh - headerReserve - minBodyReserve - actionReserve - attachReserve - paddingReserve
  const hardCap = opts.compact ? 148 : 184
  const hardMin = vh <= 240 ? 38 : 48
  return Math.max(hardMin, Math.min(hardCap, avail))
}

export function shouldOfferFullscreenEdit(text: string): boolean {
  if (!text) return false
  if (text.length >= 96) return true
  let lines = 1
  for (let i = 0; i < text.length; i++) {
    if (text.charCodeAt(i) === 10) {
      lines++
      if (lines >= 4) return true
    }
  }
  return false
}
