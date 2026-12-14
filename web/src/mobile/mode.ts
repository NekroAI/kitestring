import { useMedia, PC_MIN } from '../lib/util'
import { useViewportState } from './viewport/manager'

// 移动端与桌面外壳的唯一模式判定入口（Mobile V2 第二阶段）。
// - 宽 < 768px（竖屏手机 / 极窄分屏）：手机外壳。
// - 宽 <= 1023px 且同一方向稳定最大高度 <= 500px（典型 iPhone 横屏 844×390 / 932×430）：继续留在手机外壳，
//   保证竖屏输入切横屏时不卸载外壳、不丢失输入焦点；同时用稳定最大高度避免平板弹出软键盘缩高时误切手机外壳。
// - iPad（820×1180 / 1180×820）与桌面（>= 768px 且高 > 500px，或 >= 1024px）：保留桌面多栏外壳，软键盘由统一视口几何适配。
export const MOBILE_MAX_WIDTH = PC_MIN - 0.02
export const MOBILE_LANDSCAPE_MAX_WIDTH = 1023
export const MOBILE_LANDSCAPE_MAX_HEIGHT = 500

export function isMobileWidth(width: number): boolean {
  return width < PC_MIN
}

export function isMobileViewport(width: number, stableHeight: number): boolean {
  if (width < PC_MIN) return true
  return width <= MOBILE_LANDSCAPE_MAX_WIDTH && stableHeight > 0 && stableHeight <= MOBILE_LANDSCAPE_MAX_HEIGHT
}

export function useMobileMode(): boolean {
  const wide = useMedia(`(min-width: ${PC_MIN}px)`)
  const vp = useViewportState()
  if (!wide) return true
  return isMobileViewport(vp.layoutWidth, vp.stableLayoutHeight)
}
