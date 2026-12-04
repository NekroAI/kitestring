// 绝对时间格式化（R-558，纯函数，不依赖界面）。

const pad2 = (n: number) => String(n).padStart(2, '0')

// formatAbs：绝对时间的唯一写法（文案规范 3.9，浏览器本地时区）：
// 今天「14:05」，今年「11 月 5 日 14:05」，跨年「2025 年 11 月 5 日」。now 可传入，便于测试。
export function formatAbs(v: number, now: number = Date.now()): string {
  const d = new Date(v)
  const n = new Date(now)
  const clock = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`
  if (d.getFullYear() !== n.getFullYear()) return `${d.getFullYear()} 年 ${d.getMonth() + 1} 月 ${d.getDate()} 日`
  if (d.toDateString() === n.toDateString()) return clock
  return `${d.getMonth() + 1} 月 ${d.getDate()} 日 ${clock}`
}

// formatAbsDate：只要日期的版本：今年「11 月 5 日」，跨年「2025 年 11 月 5 日」。
export function formatAbsDate(v: number, now: number = Date.now()): string {
  const d = new Date(v)
  const md = `${d.getMonth() + 1} 月 ${d.getDate()} 日`
  return d.getFullYear() === new Date(now).getFullYear() ? md : `${d.getFullYear()} 年 ${md}`
}
