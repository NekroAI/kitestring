// 网页版本检查（R-630）：部署后已经打开的页面（含主屏应用、访客页）还在用旧前端包。
// 页面入口（HTML）不缓存、入口脚本的文件名带内容哈希：重新取一次 HTML，入口脚本的文件名变了就是有了新版本。
// 只提示、由用户点刷新，不自动刷新——输入框里没发出去的字、正在看的位置都不会被打断。

const entryRe = /\/assets\/(index-[\w-]+\.js)/

// entryOf：从页面 HTML（或其中一段）里找入口脚本的文件名；开发模式、找不到时返回空。
export function entryOf(html: string): string {
  return entryRe.exec(html)?.[1] ?? ''
}

// isNewer：当前页面用的入口和最新的不同才算有新版本；任何一边认不出来（开发模式、取到的不是页面）都按没有处理。
export const isNewer = (current: string, latest: string) => !!current && !!latest && current !== latest

export type UpdateDeps = {
  current: string
  fetchHtml: () => Promise<string>
}

// checkUpdate：取最新的页面入口和当前比对；取不到（断网、返回错误）返回 false，不打扰用户。
export async function checkUpdate({ current, fetchHtml }: UpdateDeps): Promise<boolean> {
  try {
    return isNewer(current, entryOf(await fetchHtml()))
  } catch {
    return false
  }
}

export const UPDATE_EVERY_MS = 30_000

const fetchIndex = async () => {
  const r = await fetch('/', { cache: 'no-store', credentials: 'omit', headers: { Accept: 'text/html' } })
  if (!r.ok) throw new Error(String(r.status))
  return r.text()
}

// watchUpdate：每 30 秒、回到前台、恢复网络、页面从缓存恢复时检查一次；发现新版本就通知并停止检查。返回停止函数。
export function watchUpdate(onNew: () => void, deps: Partial<UpdateDeps> = {}): () => void {
  const current = deps.current ?? entryOf(document.documentElement.outerHTML)
  if (!current) return () => {}
  const fetchHtml = deps.fetchHtml ?? fetchIndex
  let stopped = false
  let busy = false
  const wake = () => void run()
  const timer = window.setInterval(wake, UPDATE_EVERY_MS)
  const stop = () => {
    stopped = true
    window.clearInterval(timer)
    document.removeEventListener('visibilitychange', wake)
    window.removeEventListener('online', wake)
    window.removeEventListener('pageshow', wake)
  }
  const run = async () => {
    if (stopped || busy || document.visibilityState === 'hidden') return
    busy = true
    const found = await checkUpdate({ current, fetchHtml })
    busy = false
    if (found && !stopped) {
      stop()
      onNew()
    }
  }
  document.addEventListener('visibilitychange', wake)
  window.addEventListener('online', wake)
  window.addEventListener('pageshow', wake)
  return stop
}
