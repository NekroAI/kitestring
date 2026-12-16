// 视口与软键盘几何纯函数（Mobile V2 第二阶段）。
// 核心设计：彻底分离「连续可见区域几何（top / left / width / height / keyboardInset）」与「离散键盘模式（keyboardMode / occluded）」。
// - 键盘动画的每一帧（如 844 → 810 → 770 → 745 → 744 → 720 → 650 → 480 以及反向收起），可见区几何 1:1 连续跟随 visualViewport，
//   绝不在 100px 阈值处产生阶跃跳变；
// - 保持对 Safari 地址栏伸缩、双指放大、外接/浮动键盘、Android resizes-content 与反序事件（视口先缩、focusin 后到）的完整兼容。

export const KEYBOARD_OCCLUDE_MIN = 100
export const KEYBOARD_HIDE_BAR_MIN = 60
export const KEYBOARD_RESIZE_MIN = 120
export const SCALE_ZOOM_EPS = 1.01

const NON_TEXT_INPUTS = new Set([
  'checkbox',
  'radio',
  'range',
  'file',
  'color',
  'button',
  'submit',
  'reset',
  'image',
  'hidden',
])

export function isEditableElement(tag: string, type: string, editable: boolean): boolean {
  if (editable) return true
  const t = tag.toUpperCase()
  if (t === 'TEXTAREA') return true
  return t === 'INPUT' && !NON_TEXT_INPUTS.has(type.toLowerCase())
}

export type KeyboardMode = '' | 'cover' | 'resize'

export type ViewportSample = {
  layoutWidth: number
  layoutHeight: number
  // 同一方向（宽度未变）下记录到的最大布局高度（用于识别 Android resizes-content 与区分键盘缩高和物理矮屏）
  maxLayoutHeight: number
  vvWidth: number
  vvHeight: number
  vvTop: number
  vvLeft: number
  scale: number
  editing: boolean
  // 指针刚落在可编辑元素 / 输入栏内但 focusin 尚未触发（兼容 iOS 反序事件：视口先缩、focusin 晚到）
  pendingEdit?: boolean
  // 上一帧是否已处于 visualViewport 覆盖跟随态（用于键盘收起动画中焦点先失焦时的连续回升，避免反向跳变）
  wasCover?: boolean
  hasVisualViewport: boolean
}

export type ViewportGeometry = {
  top: number
  left: number
  width: number
  height: number
  keyboardInset: number
  keyboardMode: KeyboardMode
  // 软键盘是否已显著遮挡（用于隐藏底部悬浮导航栏、触发长表单字段滚入视野等离散 UI 决策）
  occluded: boolean
  // 当前是否在连续跟随 visualViewport 覆盖高度（供下一帧作为 wasCover 传入）
  followingCover: boolean
  zoomed: boolean
}

// computeViewportGeometry：根据真实采样计算外壳占用的可见区与键盘模式。
// 原则：
// 1. 用户双指放大（scale >= 1.01）时不强制缩回或平移界面，保留布局视口几何。
// 2. 存在 visualViewport 且未放大时：
//    - 以下任一条件成立即连续跟随 visualViewport（消除 100px 阈值处的几何跳变）：
//      (a) 正在编辑（editing）且 visualViewport 变矮或产生偏移（covered > 0 || vvTop > 0）；
//      (b) 上一帧正处于覆盖态（wasCover）且尚未完全回弹到布局高度（covered > 0 || vvTop > 0），确保收起动画也逐帧连续；
//      (c) covered >= KEYBOARD_OCCLUDE_MIN（反序事件：视口先缩、focusin 晚到）；
//      (d) vvTop > 0 && covered > 0（系统已发生视口平移与遮挡）。
//    - 非编辑态且非收起过渡中的小幅差值（如 Safari 地址栏微动，< 100px 且 vvTop === 0）不误触发覆盖模式。
// 3. 浏览器已自行缩小布局视口（covered === 0 且 editing && maxLayoutHeight - layoutHeight >= 120px，典型为 Android resizes-content）：
//    top = 0、height = layoutHeight、keyboardInset = 0（绝不二次扣键盘高度），mode = 'resize'。
// 4. 外接键盘或浮动键盘（无几何遮挡）：top = 0、height = layoutHeight、keyboardInset = 0、mode = ''。
export function computeViewportGeometry(s: ViewportSample): ViewportGeometry {
  const layoutW = Math.max(0, Math.round(s.layoutWidth))
  const layoutH = Math.max(0, Math.round(s.layoutHeight))
  const scale = Number.isFinite(s.scale) && s.scale > 0 ? s.scale : 1
  const zoomed = scale >= SCALE_ZOOM_EPS

  if (!s.hasVisualViewport || zoomed) {
    const resized = !zoomed && s.editing && s.maxLayoutHeight - layoutH >= KEYBOARD_RESIZE_MIN
    return {
      top: 0,
      left: 0,
      width: layoutW,
      height: layoutH,
      keyboardInset: 0,
      keyboardMode: resized ? 'resize' : '',
      occluded: resized,
      followingCover: false,
      zoomed,
    }
  }

  const vvW = Math.max(0, Math.round(s.vvWidth))
  const vvH = Math.max(0, Math.round(s.vvHeight))
  const vvTop = Math.max(0, Math.round(s.vvTop))
  const vvLeft = Math.max(0, Math.round(s.vvLeft))
  const covered = Math.max(0, layoutH - vvH)
  const hasGap = covered > 0 || vvTop > 0

  const shouldFollowCover =
    hasGap &&
    (s.editing || !!s.pendingEdit || !!s.wasCover || covered >= KEYBOARD_OCCLUDE_MIN || (vvTop > 0 && covered > 0))

  if (shouldFollowCover) {
    const clampedH = Math.min(layoutH, vvH)
    const clampedTop = Math.min(Math.max(0, layoutH - clampedH), vvTop)
    const inset = Math.max(0, layoutH - clampedTop - clampedH)
    // 离散遮挡态带温和阈值，避免轻微波动反复隐藏/重绘悬浮底栏，同时几何高度始终 100% 连续
    const occluded = covered >= KEYBOARD_HIDE_BAR_MIN || (!!s.wasCover && covered >= 24)
    return {
      top: clampedTop,
      left: vvLeft,
      width: vvW > 0 ? Math.min(layoutW, vvW) : layoutW,
      height: clampedH,
      keyboardInset: inset,
      keyboardMode: 'cover',
      occluded,
      followingCover: true,
      zoomed: false,
    }
  }

  // 浏览器已经缩小布局视口（Android resizes-content 等）：不重复补偿 inset
  const resized = s.editing && s.maxLayoutHeight - layoutH >= KEYBOARD_RESIZE_MIN
  return {
    top: 0,
    left: 0,
    width: layoutW,
    height: layoutH,
    keyboardInset: 0,
    keyboardMode: resized ? 'resize' : '',
    occluded: resized,
    followingCover: false,
    zoomed: false,
  }
}

export function sameGeometry(a: ViewportGeometry | null, b: ViewportGeometry): boolean {
  if (!a) return false
  return (
    a.top === b.top &&
    a.left === b.left &&
    a.width === b.width &&
    a.height === b.height &&
    a.keyboardInset === b.keyboardInset &&
    a.keyboardMode === b.keyboardMode &&
    a.occluded === b.occluded &&
    a.followingCover === b.followingCover &&
    a.zoomed === b.zoomed
  )
}

// computeRevealDelta：长表单中仅在目标字段确实越出可见容器上下界时，计算最小必要滚动增量。
// 字段已完整可见时返回 0（不额外滚动）。字段高于容器时优先展示下沿（光标输入处）。
export function computeRevealDelta(
  field: { top: number; bottom: number },
  bounds: { top: number; bottom: number },
  margin = 12,
): number {
  const lo = bounds.top + margin
  const hi = bounds.bottom - margin
  if (hi <= lo) return 0
  if (field.bottom > hi) return Math.round(field.bottom - hi)
  if (field.top < lo) return Math.round(field.top - lo)
  return 0
}
