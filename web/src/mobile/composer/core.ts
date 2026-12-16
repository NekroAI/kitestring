// 移动端统一输入区尺寸策略纯函数（第 3.2 / 5.5 节）

export type ComposerSizingOpts = {
  viewportHeight: number
  hasAttachments?: boolean
  hasActionRow?: boolean
  // 移动端长文本独立底部工具条（清空/全屏编辑，约 36px，位于 textarea 滚动区之外）
  hasToolsBar?: boolean
  // 页面顶部固定头部的实际高度（如会话详情页头或紧凑单行头）
  headerReserve?: number
  // 正文/消息列表必须保底留出的可读高度
  minBodyReserve?: number
  compact?: boolean
}

export function computeComposerMaxHeight(opts: ComposerSizingOpts): number {
  const vh = Math.max(160, Math.round(opts.viewportHeight || 768))
  const tight = vh <= 260
  const mediumShort = vh <= 360
  const headerReserve = opts.headerReserve ?? (tight ? 42 : 52)
  const minBodyReserve =
    opts.minBodyReserve ??
    (tight ? Math.max(36, Math.round(vh * 0.22)) : mediumShort ? Math.max(54, Math.round(vh * 0.22)) : Math.min(144, Math.round(vh * 0.28)))
  const actionReserve = opts.hasActionRow ? (tight ? 44 : 56) : 0
  const attachReserve = opts.hasAttachments ? (tight ? 54 : 62) : 0
  const toolsReserve = opts.hasToolsBar ? (tight ? 32 : 38) : 0
  const paddingReserve = tight ? 14 : 26

  const avail = vh - headerReserve - minBodyReserve - actionReserve - attachReserve - toolsReserve - paddingReserve
  const hardCap = opts.compact ? 148 : 184
  // 矮屏下绝不为了维持固定下限而把输入栏或发送按钮推出视口，仅在有富余空间时放宽
  const hardMin = tight ? 36 : mediumShort ? 40 : 48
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
