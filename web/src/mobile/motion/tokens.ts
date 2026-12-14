// 纸鸢移动端统一动效与手势物理令牌（Mobile V2 第二阶段，第四节）。
// 全站移动端交互统一从此处取值，禁止在各业务页面零散硬编码 duration / easing / threshold。

export const MOTION_DURATION = {
  // 即时按压反馈（60～100ms）
  press: 80,
  // 轻量颜色、选中、图标状态变化（120～180ms）
  state: 150,
  // 局部内容切换与标签过渡（180～240ms）
  swap: 210,
  // 完整二级页面进入与返回（260～340ms）
  pageEnter: 290,
  pageExit: 260,
  // 底部弹层与菜单（280～380ms）
  sheetEnter: 320,
  sheetExit: 240,
  // 审批完成与印章反馈（350～500ms，兼容既有 3 秒撤销语义）
  seal: 420,
} as const

export const MOTION_EASE = {
  // 纸鸢标准空间进出（贴近 iOS UINavigationController，前快后稳，无廉价过冲）
  spatial: 'cubic-bezier(0.22, 1, 0.36, 1)',
  // 退场收尾（干脆利落）
  exit: 'cubic-bezier(0.32, 0.72, 0, 1)',
  // 柔和透明与色彩过渡
  soft: 'cubic-bezier(0.2, 0.8, 0.2, 1)',
} as const

// 连续手势统一物理阈值（CSS px / px·ms⁻¹）
export const GESTURE_PHYSICS = {
  // 屏幕左缘返回识别窄带（仅独立 PWA 生效，浏览器留给系统原生返回）
  edgeWidth: 26,
  // 边缘返回提交位移 / 速度 / 方向夹角比
  edgeSlop: 10,
  edgeCommitRatio: 0.32,
  edgeCommitMinPx: 84,
  edgeCommitVx: 0.45,
  edgeMaxRatioY: 0.65,
  // 详情横滑切换相邻条目（死区、完整行程、轻拂下限与速度）
  pagerSlop: 16,
  pagerThreshold: 104,
  pagerFlickMinPx: 44,
  pagerFlickVx: 0.55,
  pagerEdgePreviewOffset: 116,
  // 底部弹层把手下拉关闭
  sheetClosePx: 76,
  sheetCloseVy: 0.45,
  sheetUpRubLimit: 18,
  // 底部胶囊横拖死区与边缘阻尼
  tabDragSlop: 8,
  tabRubFactor: 0.22,
  // 审批列表左滑展开
  rowSlop: 10,
  rowFlickVx: 0.4,
  rowOpenRatio: 0.45,
} as const

export function prefersReducedMotion(): boolean {
  return typeof window !== 'undefined' && typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches
}
