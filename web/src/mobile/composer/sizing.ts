import { useViewportState } from '../viewport/manager'
import { computeComposerMaxHeight, shouldOfferFullscreenEdit, type ComposerSizingOpts } from './core'

export { computeComposerMaxHeight, shouldOfferFullscreenEdit, type ComposerSizingOpts }

export function useComposerMaxHeight(opts: {
  hasAttachments?: boolean
  hasActionRow?: boolean
  compact?: boolean
  enabled?: boolean
}): number | undefined {
  const vp = useViewportState()
  if (opts.enabled === false) return undefined
  return computeComposerMaxHeight({
    viewportHeight: vp.heightBucket || 768,
    hasAttachments: opts.hasAttachments,
    hasActionRow: opts.hasActionRow,
    compact: opts.compact,
  })
}
