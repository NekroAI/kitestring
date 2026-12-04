import { useSyncExternalStore } from 'react'
import { createThemeStore, resolveDark, THEME_DARK, THEME_KEY, THEME_LIGHT, type ThemePref } from './themeStore'

export { THEME_DARK, THEME_LIGHT, type ThemePref }

function local(): Storage | null {
  try {
    return typeof window === 'undefined' ? null : window.localStorage
  } catch {
    return null
  }
}

const store = createThemeStore(local())
let listening = false

function apply(pref: ThemePref) {
  if (typeof document === 'undefined' || typeof window === 'undefined') return
  const dark = resolveDark(pref, window.matchMedia('(prefers-color-scheme: dark)').matches)
  document.documentElement.classList.toggle('dark', dark)
  // 状态栏颜色（R-510）：index.html 里深浅各一份（按系统），这里两份都改成当前主题的底色，手动切换时也跟着变
  document.querySelectorAll('meta[name="theme-color"]').forEach((m) => m.setAttribute('content', dark ? THEME_DARK : THEME_LIGHT))
}

function ensureListeners() {
  if (listening || typeof window === 'undefined') return
  listening = true
  const m = window.matchMedia('(prefers-color-scheme: dark)')
  m.addEventListener('change', () => {
    if (store.get() === 'system') apply('system')
  })
  window.addEventListener('storage', (e) => {
    if (e.key !== THEME_KEY) return
    apply(store.syncFromStorage(e.newValue))
  })
}

export function setThemePref(next: ThemePref) {
  ensureListeners()
  apply(store.set(next))
}

// initTheme 在渲染前调用，避免闪烁。
export function initTheme() {
  ensureListeners()
  apply(store.get())
}

function subscribe(fn: () => void) {
  ensureListeners()
  return store.subscribe(fn)
}

export function useTheme(): [ThemePref, (p: ThemePref) => void] {
  const pref = useSyncExternalStore<ThemePref>(subscribe, store.get, () => 'system')
  return [pref, setThemePref]
}
