import { refKind, type RefKind } from './refmark.ts'

// 引用预览纸（RefPeek）栈操作与素材预览态布局纯函数（R-699）。

export type PeekTargetKind = Exclude<RefKind, 'secret'>

export function peekKind(code: string): PeekTargetKind | null {
  const k = refKind(code)
  return k && k !== 'secret' ? k : null
}

// peekOpen：从主抽屉点击引用。点到当前主对象自己忽略；再点一次栈内唯一一条 = 收起；否则替换为新一条。
export function peekOpen(stack: readonly string[], main: string | null | undefined, code: string): string[] {
  if (code === main || !peekKind(code)) return [...stack]
  if (stack.length === 1 && stack[0] === code) return []
  return [code]
}

// peekPush：在预览纸内部点击引用（变体、所属/取代素材、文档内链等）压入栈顶；已在栈顶则不重复压入。
export function peekPush(stack: readonly string[], main: string | null | undefined, code: string): string[] {
  if (code === main || !peekKind(code)) return [...stack]
  if (stack[stack.length - 1] === code) return [...stack]
  return [...stack, code]
}

export function peekBack(stack: readonly string[]): string[] {
  return stack.slice(0, -1)
}

// resolveAssetLinkOpen：素材详情内点击关联素材（变体 / 所属 / 取代）时的目标分发：
// 在预览纸中优先压栈（不污染 URL）；在讨论页等自定义导航上下文中走 nav.open；仅在资源库页自身写 URL。
export function resolveAssetLinkOpen(opts: {
  code: string
  peek?: ((code: string) => void) | null
  navOpen?: ((code: string) => void) | null
  urlOpen: (code: string) => void
}): 'peek' | 'nav' | 'url' {
  if (opts.peek) {
    opts.peek(opts.code)
    return 'peek'
  }
  if (opts.navOpen) {
    opts.navOpen(opts.code)
    return 'nav'
  }
  opts.urlOpen(opts.code)
  return 'url'
}

// assetChromeMode：协调 AssetBody 顶栏/底栏与 RefPeek 顶栏，避免预览态出现双关闭按钮或多余操作条。
export function assetChromeMode({ layout, peek }: { layout: 'drawer' | 'stage'; peek?: boolean }) {
  const onStage = layout === 'stage'
  const isPeek = !!peek && !onStage
  return {
    showHeaderBack: !onStage && !isPeek,
    showHeaderClose: !onStage && !isPeek,
    showFooter: !isPeek,
    showDelete: !isPeek,
    fullscreenDetailOnly: isPeek,
  }
}
