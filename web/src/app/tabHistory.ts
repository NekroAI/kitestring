import { useLayoutEffect } from 'react'
import { useLocation, useNavigate, useNavigationType } from 'react-router'
import { nextLevel, LEVEL_KEY, parseLevel, switchPlan, tabOf, type Level } from '../lib/tabStack'

// 手机底部导航的历史栈（R-532，规则见 lib/tabStack.ts）：切换导航页不压栈，左滑 / 返回只在当前这一格里后退。

const histIdx = (): number | undefined => (window.history.state as { idx?: number } | null)?.idx ?? undefined

// 屏幕上这条记录的位置，和它对应的历史序号
let shown: Level | undefined
let shownIdx: number | undefined
// 下一次导航是底部导航切过来的
let switching = false

// useTabHistory：外壳里装一次，给每条历史记录记下它在哪一格、离起点几步（写进这条记录的 history.state）
export function useTabHistory() {
  const loc = useLocation()
  const type = useNavigationType()
  useLayoutEffect(() => {
    const state = window.history.state as Record<string, unknown> | null
    const stored = parseLevel(state)
    const level = nextLevel({ type, stored, switching, prev: shown, tab: tabOf(loc.pathname) })
    switching = false
    shown = level
    shownIdx = histIdx()
    if (stored?.tab !== level.tab || stored.depth !== level.depth) window.history.replaceState({ ...(state ?? {}), [LEVEL_KEY]: level }, '')
  }, [loc.key]) // eslint-disable-line react-hooks/exhaustive-deps
}

// 网址先变、页面后画：手上这条记录可能还没记上位置，按上一条推算
const currentLevel = (): Level | undefined => {
  const stored = parseLevel(window.history.state)
  if (stored) return stored
  const idx = histIdx()
  if (!shown || idx === undefined || shownIdx === undefined || idx === shownIdx) return shown
  const tab = tabOf(window.location.pathname)
  if (idx > shownIdx && shown.tab === tab) return { tab, depth: shown.depth + (idx - shownIdx) }
  return { tab, depth: 0 }
}

// 等「先退回起点」落地的那次切换
let landing: { idx: number; to: string; land: (to: string) => void; timer: number } | undefined
const finish = () => {
  const p = landing
  if (!p) return
  landing = undefined
  window.clearTimeout(p.timer)
  p.land(p.to)
}
if (typeof window !== 'undefined') {
  // 挂在 window 的捕获阶段，比路由自己的监听先跑：路由看不到这次中间的后退，中间那页不会画出来
  window.addEventListener(
    'popstate',
    (e) => {
      if (!landing) return
      if (histIdx() !== landing.idx) {
        // 等待时别人动了历史（比如又左滑了一下）：以那次为准
        window.clearTimeout(landing.timer)
        landing = undefined
        return
      }
      e.stopImmediatePropagation()
      finish()
    },
    true,
  )
}

// useSwitchTab：底部导航切到 to。不新加历史记录；当前在这一格的二级页 / 详情里时，先退回这一格的起点再换。
// 点的是自己这一格：退回它的起点（像原生标签栏再点一下回到首页）。
export function useSwitchTab() {
  const navigate = useNavigate()
  return (to: string) => {
    const land = (href: string) => {
      switching = true
      navigate(href, { replace: true })
    }
    if (landing) {
      landing.to = to
      return
    }
    const idx = histIdx()
    const target = tabOf(new URL(to, window.location.origin).pathname)
    const plan = switchPlan(currentLevel(), idx, target)
    if (!plan.back) return land(to)
    window.history.go(-plan.back)
    if (plan.then === 'none') return
    // 1 秒还没退到，就原地换（极少见：浏览器拒绝了后退）
    landing = { idx: idx! - plan.back, to, land, timer: window.setTimeout(finish, 1000) }
  }
}
