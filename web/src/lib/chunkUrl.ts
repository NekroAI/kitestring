// 动态分包 URL 提取与重试参数构造（纯逻辑，供 ui/lazy.tsx 与单元测试共用，第 3.7 节）

export function extractChunkUrl(loader: () => Promise<unknown>, baseUrl: string): string | null {
  try {
    const src = Function.prototype.toString.call(loader)
    const m = src.match(/import\(\s*['"`]([^'"`\s]+\.m?js(?:\?[^'"`]*)?)['"`]\s*\)/)
    if (!m) return null
    return new URL(m[1], baseUrl).href
  } catch {
    return null
  }
}

export function withRetryParam(url: string, attempt: number): string {
  const u = new URL(url)
  u.searchParams.set('retry', String(attempt))
  return u.href
}
