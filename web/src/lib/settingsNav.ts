// 设置页分组选中与全局导航高亮规则（R-576）：
// - 「设置」入口统一跳 /settings（不拼 ?tab=）：手机端无 tab 参数时先显示分组列表，点某一组再进入二级页；
//   带 ?tab=<id> 的深链（如「设置 → 访问地址」/settings?tab=access、「设备」/settings?tab=devices）仍直接打开该分组。
// - 桌面端无 tab 参数时按 defaultTab（全局设置为 harness，其它设置页为首项）选中默认分组，外观和行为不变。

export function resolveSettingsTab<T extends { id: string }>(
  cats: readonly T[],
  tabParam: string | null,
  defaultTab?: string,
): { open: boolean; cur: T } {
  const matched = tabParam ? cats.find((c) => c.id === tabParam) : undefined
  const fallback = (defaultTab ? cats.find((c) => c.id === defaultTab) : undefined) ?? cats[0]
  return { open: !!matched, cur: matched ?? fallback }
}

export function isGlobalNavActive(key: 'secrets' | 'devices' | 'settings', pathname: string, tab: string | null): boolean {
  if (key === 'secrets') return pathname === '/secrets'
  if (key === 'devices') return pathname === '/settings' && tab === 'devices'
  return pathname === '/settings' && tab !== 'devices'
}
