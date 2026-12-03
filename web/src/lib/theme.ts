import { useEffect, useState } from 'react'
import { loadPref, savePref } from './util'

export type ThemePref = 'system' | 'light' | 'dark'
const KEY = 'ks.theme'
export const THEME_LIGHT = '#f4f0e6'
export const THEME_DARK = '#161b28'

function apply(pref: ThemePref) {
  const dark = pref === 'dark' || (pref === 'system' && window.matchMedia('(prefers-color-scheme: dark)').matches)
  document.documentElement.classList.toggle('dark', dark)
  // 状态栏颜色（R-510）：index.html 里深浅各一份（按系统），这里两份都改成当前主题的底色，手动切换时也跟着变
  document.querySelectorAll('meta[name="theme-color"]').forEach((m) => m.setAttribute('content', dark ? THEME_DARK : THEME_LIGHT))
}

// initTheme 在渲染前调用，避免闪烁。
export function initTheme() {
  apply(loadPref<ThemePref>(KEY, 'system'))
}

export function useTheme(): [ThemePref, (p: ThemePref) => void] {
  const [pref, setPref] = useState<ThemePref>(() => loadPref<ThemePref>(KEY, 'system'))
  useEffect(() => {
    apply(pref)
    if (pref !== 'system') return
    const m = window.matchMedia('(prefers-color-scheme: dark)')
    const on = () => apply('system')
    m.addEventListener('change', on)
    return () => m.removeEventListener('change', on)
  }, [pref])
  return [
    pref,
    (p) => {
      savePref(KEY, p)
      setPref(p)
    },
  ]
}
