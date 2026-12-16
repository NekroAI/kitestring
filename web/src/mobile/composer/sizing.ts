import { useViewportState } from '../viewport/manager'
import { computeComposerMaxHeight, shouldOfferFullscreenEdit, type ComposerSizingOpts } from './core'
import { scrollTextareaCaretIntoView } from './caret'

export { computeComposerMaxHeight, shouldOfferFullscreenEdit, scrollTextareaCaretIntoView, type ComposerSizingOpts }

// 按当前真实可见视口高度与实际顶栏/附件/工具条占用动态计算输入区文本框最大高度，
// 防止 375×667、844×390 横屏等矮视口下输入区和发送按钮被推出可视范围。
export function useComposerMaxHeight(opts: Omit<ComposerSizingOpts, 'viewportHeight'> = {}): number {
  const vp = useViewportState()
  return computeComposerMaxHeight({
    viewportHeight: vp.visibleHeight || vp.heightBucket || (typeof window !== 'undefined' ? window.innerHeight : 768),
    hasAttachments: opts.hasAttachments,
    hasActionRow: opts.hasActionRow,
    hasToolsBar: opts.hasToolsBar,
    headerReserve: opts.headerReserve,
    minBodyReserve: opts.minBodyReserve,
    compact: opts.compact,
  })
}
