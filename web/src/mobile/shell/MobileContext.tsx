import { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from 'react'

export type MobileShellContextValue = {
  // 是否正运行在独立 MobileShell 内
  active: boolean
  // 全屏二级页面（详情、审批、编辑、搜索等）的 Portal 挂载点
  stackHost: HTMLElement | null
  // 当前打开的全屏栈层 ID 列表（最后一个为最顶层活动页）
  layers: string[]
  // 注册 / 注销全屏页层，返回注销函数
  pushLayer: (id: string) => () => void
  // 一级页正文主滚动容器
  contentEl: HTMLElement | null
  // 子页面是否已接管主滚动容器的阅读锚点归属权（接管后 MobileShell 路由级默认锚点自动退让，绝不双管齐下）
  scrollOwned: boolean
  claimScrollOwner: () => () => void
  // 命令式更新底层视差与暗幕进度（0 = 完全揭开，1 = 完全盖住，null = 清除内联覆盖，零 React 渲染）
  setBackdropProgress: (progress: number | null, animateMs?: number) => void
}

const DEFAULT_CTX: MobileShellContextValue = {
  active: false,
  stackHost: null,
  layers: [],
  pushLayer: () => () => {},
  contentEl: null,
  scrollOwned: false,
  claimScrollOwner: () => () => {},
  setBackdropProgress: () => {},
}

const MobileShellCtx = createContext<MobileShellContextValue>(DEFAULT_CTX)

export function MobileShellProvider({
  stackHost,
  contentEl,
  setBackdropProgress = () => {},
  children,
}: {
  stackHost: HTMLElement | null
  contentEl: HTMLElement | null
  setBackdropProgress?: (progress: number | null, animateMs?: number) => void
  children: ReactNode
}) {
  const [layers, setLayers] = useState<string[]>([])
  const [ownerCount, setOwnerCount] = useState(0)

  const pushLayer = useCallback((id: string) => {
    setLayers((prev) => (prev.includes(id) ? prev : [...prev, id]))
    return () => {
      setLayers((prev) => prev.filter((x) => x !== id))
    }
  }, [])

  const claimScrollOwner = useCallback(() => {
    setOwnerCount((c) => c + 1)
    return () => {
      setOwnerCount((c) => Math.max(0, c - 1))
    }
  }, [])

  const value = useMemo<MobileShellContextValue>(
    () => ({
      active: true,
      stackHost,
      layers,
      pushLayer,
      contentEl,
      scrollOwned: ownerCount > 0,
      claimScrollOwner,
      setBackdropProgress,
    }),
    [stackHost, layers, pushLayer, contentEl, ownerCount, claimScrollOwner, setBackdropProgress],
  )

  return <MobileShellCtx.Provider value={value}>{children}</MobileShellCtx.Provider>
}

export function useMobileShell(): MobileShellContextValue {
  return useContext(MobileShellCtx)
}
