// 外观偏好（R-538）：深色 / 浅色 / 跟随系统，所有使用处（侧栏、设置页、命令面板）共享同一份状态，
// 任一处修改立即同步，并持久化到 localStorage；其他同源标签页修改时通过 storage 事件同步。

export type ThemePref = 'system' | 'light' | 'dark'

export const THEME_KEY = 'ks.theme'
export const THEME_LIGHT = '#f4f0e6'
export const THEME_DARK = '#161b28'

type Store = Pick<Storage, 'getItem' | 'setItem'>

export function parseTheme(raw: unknown): ThemePref {
  return raw === 'light' || raw === 'dark' || raw === 'system' ? raw : 'system'
}

export function resolveDark(pref: ThemePref, systemDark: boolean): boolean {
  return pref === 'dark' || (pref === 'system' && systemDark)
}

function decodeStored(raw: string | null): ThemePref {
  if (raw == null) return 'system'
  try {
    return parseTheme(JSON.parse(raw))
  } catch {
    return parseTheme(raw)
  }
}

export function createThemeStore(storage: Store | null | undefined) {
  let current: ThemePref | null = null
  const listeners = new Set<() => void>()

  function readFromStorage(): ThemePref {
    try {
      return decodeStored(storage?.getItem(THEME_KEY) ?? null)
    } catch {
      return 'system'
    }
  }

  function get(): ThemePref {
    if (current === null) current = readFromStorage()
    return current
  }

  function notify() {
    listeners.forEach((fn) => fn())
  }

  function set(next: ThemePref): ThemePref {
    const valid = parseTheme(next)
    try {
      storage?.setItem(THEME_KEY, JSON.stringify(valid))
    } catch {
      /* 隐私模式等写不进时只在内存里 */
    }
    if (current === valid) return valid
    current = valid
    notify()
    return valid
  }

  function syncFromStorage(raw: string | null): ThemePref {
    const next = decodeStored(raw)
    if (current === next) return next
    current = next
    notify()
    return next
  }

  function subscribe(fn: () => void): () => void {
    listeners.add(fn)
    return () => {
      listeners.delete(fn)
    }
  }

  return { get, set, syncFromStorage, subscribe }
}
