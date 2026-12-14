import { useCallback, useEffect, useLayoutEffect, useRef } from 'react'
import { computeRestoredScrollTop, pickAnchorFromBoxes, type ItemBox, type ScrollAnchor } from './anchor'
import { getScrollAnchor, saveScrollAnchor } from './store'
import { useMobileShell } from '../shell/MobileContext'

// 统一的正文阅读位置保存与恢复 Hook（Mobile V2 第二阶段，第 3.3 / 3.5 节）。
// 关键不变量：
// 1. 同一个滚动容器在同一时刻只允许一个明确控制者（子页面通过 claimOwner 接管，MobileShell 默认锚点自动退让）。
// 2. 切换内容 / 离开页面前通过 saveNow() / flushActiveScrollAnchor() 在旧 DOM 仍有效时同步落盘；
//    绝不在 React effect cleanup 中重新扫描已经换过内容的 DOM 写入旧 key。
// 3. 锚点采集使用 O(log N) 二分定位可视窗口起点，仅测量窗口内少量可见节点，避免大列表线性扫描。
// 4. 恢复任务带上限与用户触摸让权：一旦用户触摸 / 滚轮 / 指针按下，立刻取消恢复。

const activeSavers = new Map<HTMLElement, () => void>()

// flushActiveScrollAnchor：在触发底部导航切换等跨路由跳转前同步保存当前未变更 DOM 的阅读锚点。
export function flushActiveScrollAnchor(el?: HTMLElement | null) {
  if (el) {
    activeSavers.get(el)?.()
    return
  }
  activeSavers.forEach((fn) => fn())
}

// captureContainerAnchor：O(log N) 二分定位当前可视区附近条目，避免大列表 O(N) 全表 getBoundingClientRect。
export function captureContainerAnchor(el: HTMLElement, contextKey: string): ScrollAnchor {
  const sr = el.getBoundingClientRect()
  const nodes = el.querySelectorAll<HTMLElement>('[data-anchor-id]')
  const len = nodes.length
  if (!len || sr.height <= 0) {
    return pickAnchorFromBoxes([], sr.height, el.scrollTop, contextKey)
  }

  // 二分查找第一个底边进入可视区上方缓冲带（bottom > -120）的条目
  let lo = 0
  let hi = len - 1
  let start = 0
  while (lo <= hi) {
    const mid = (lo + hi) >> 1
    const r = nodes[mid].getBoundingClientRect()
    if (r.bottom - sr.top >= -120) {
      start = mid
      hi = mid - 1
    } else {
      lo = mid + 1
    }
  }

  // 向前回看最多 2 条确保不漏掉紧贴上沿的邻项，向后最多采集可视区内少量条目
  const from = Math.max(0, start - 2)
  const boxes: ItemBox[] = []
  for (let i = from; i < len && boxes.length < 14; i++) {
    const node = nodes[i]
    const id = node.dataset.anchorId
    if (!id) continue
    const r = node.getBoundingClientRect()
    const top = r.top - sr.top
    const bottom = r.bottom - sr.top
    if (bottom < -200) continue
    boxes.push({ id, top, bottom })
    if (top > sr.height + 160 && boxes.length >= 6) break
  }
  return pickAnchorFromBoxes(boxes, sr.height, el.scrollTop, contextKey)
}

export function useScrollAnchor(
  el: HTMLElement | null,
  key: string,
  opts: {
    enabled?: boolean
    // 子页面按细粒度上下文（如需求状态页签、工作台分段）声明唯一归属权，使 MobileShell 路由级锚点自动退让
    claimOwner?: boolean
    // 显式跳转（如定位到最新证据 / 指定锚点）优先于历史阅读位置
    skipRestore?: boolean
    // 切到一个尚未保存锚点的新上下文时是否复位滚动到顶部（子页签切换应复位，同页路由重载不强制清零）
    resetOnMissing?: boolean
    // 内容就绪信号（例如列表条数变化），用于数据晚到时完成有界恢复
    readySignal?: string | number
  } = {},
) {
  const { enabled = true, claimOwner = false, skipRestore = false, resetOnMissing = false, readySignal = 0 } = opts
  const { claimScrollOwner } = useMobileShell()
  const userTouched = useRef(false)
  const restoringRef = useRef(false)
  const prevKeyRef = useRef<string | null>(null)
  const keyRef = useRef(key)
  const elRef = useRef(el)
  keyRef.current = key
  elRef.current = el

  // 向 MobileShell 声明对主滚动容器的唯一控制权（同步于 layout 阶段；二级页覆盖期间也保持归属，避免返回首帧被宿主误接管重置 scrollTop）
  useLayoutEffect(() => {
    if (!claimOwner) return
    return claimScrollOwner()
  }, [claimOwner, claimScrollOwner])

  const saveNow = useCallback(() => {
    const curEl = elRef.current
    if (!curEl || !enabled) return
    saveScrollAnchor(keyRef.current, captureContainerAnchor(curEl, keyRef.current))
  }, [enabled])

  // 滚动停止防抖保存 + 切后台保存 + 登记为全局当前活跃保存器（注意：cleanup 绝不再读已换掉的 DOM！）
  useEffect(() => {
    if (!el || !enabled) return
    const saveForKey = () => {
      if (restoringRef.current) return
      saveScrollAnchor(key, captureContainerAnchor(el, key))
    }
    activeSavers.set(el, saveForKey)
    let timer = 0
    const onScroll = () => {
      if (restoringRef.current) return
      if (timer) window.clearTimeout(timer)
      timer = window.setTimeout(() => {
        timer = 0
        saveScrollAnchor(key, captureContainerAnchor(el, key))
      }, 120)
    }
    const onHide = () => {
      if (document.visibilityState === 'hidden') saveForKey()
    }
    el.addEventListener('scroll', onScroll, { passive: true })
    document.addEventListener('visibilitychange', onHide)
    return () => {
      if (timer) window.clearTimeout(timer)
      if (activeSavers.get(el) === saveForKey) activeSavers.delete(el)
      el.removeEventListener('scroll', onScroll)
      document.removeEventListener('visibilitychange', onHide)
    }
  }, [el, key, enabled])

  // 恢复已保存的阅读位置（带身份、有界、用户交互立即取消）
  useEffect(() => {
    if (!el || !enabled || skipRestore) return
    const keyChanged = prevKeyRef.current !== key
    prevKeyRef.current = key
    const saved = getScrollAnchor(key)
    if (!saved || (saved.fallbackScrollTop <= 0 && !saved.itemId)) {
      // 仅在真正切换到新上下文 key 时复位到顶部；从二级详情层返回同一列表页时绝不把现有 scrollTop 归零
      if (keyChanged && resetOnMissing && el.scrollTop !== 0) {
        restoringRef.current = true
        el.scrollTop = 0
        requestAnimationFrame(() => {
          restoringRef.current = false
        })
      }
      return
    }
    // 同一 key 从覆盖层恢复且当前已经在非零位置：保持底层原生滚动位置纹丝不动
    if (!keyChanged && el.scrollTop > 0) return

    userTouched.current = false
    restoringRef.current = true
    let cancelled = false
    let attempts = 0
    const MAX_ATTEMPTS = 8
    const startAt = performance.now()
    const MAX_MS = 1200

    const finishRestore = () => {
      cancelled = true
      restoringRef.current = false
    }
    const cancel = () => {
      userTouched.current = true
      finishRestore()
    }
    el.addEventListener('touchstart', cancel, { passive: true, once: true })
    el.addEventListener('pointerdown', cancel, { passive: true, once: true })
    el.addEventListener('wheel', cancel, { passive: true, once: true })

    const apply = (): boolean => {
      if (cancelled || userTouched.current) return true
      attempts++
      const sr = el.getBoundingClientRect()
      const maxScrollTop = Math.max(0, el.scrollHeight - el.clientHeight)
      const res = computeRestoredScrollTop({
        anchor: saved,
        currentScrollTop: el.scrollTop,
        maxScrollTop,
        findItemTop: (id) => {
          const node = el.querySelector<HTMLElement>(`[data-anchor-id="${CSS.escape(id)}"]`)
          return node ? node.getBoundingClientRect().top - sr.top : null
        },
      })
      if (Math.abs(el.scrollTop - res.targetTop) > 1) {
        el.scrollTop = res.targetTop
      }
      if (!res.usedFallback) return true
      if (maxScrollTop >= saved.fallbackScrollTop - 2) return true
      return attempts >= MAX_ATTEMPTS || performance.now() - startAt >= MAX_MS
    }

    const done = apply()
    let ro: ResizeObserver | null = null
    if (done) {
      requestAnimationFrame(() => {
        if (!cancelled) restoringRef.current = false
      })
    } else if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(() => {
        if (apply()) {
          ro?.disconnect()
          ro = null
          requestAnimationFrame(() => {
            if (!cancelled) restoringRef.current = false
          })
        }
      })
      ro.observe(el)
      if (el.firstElementChild) ro.observe(el.firstElementChild)
    } else {
      restoringRef.current = false
    }

    return () => {
      finishRestore()
      ro?.disconnect()
      el.removeEventListener('touchstart', cancel)
      el.removeEventListener('pointerdown', cancel)
      el.removeEventListener('wheel', cancel)
    }
  }, [el, key, enabled, skipRestore, resetOnMissing, readySignal])

  return { saveNow }
}
