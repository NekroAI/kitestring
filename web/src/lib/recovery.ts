// 移动端与实时恢复策略（Mobile V2 第 5.1 / 5.3 节）：
// 1. 合并短时间内连续到达的唤醒信号（pageshow / visibilitychange / online / focus），避免重复重连与重复拉取；
// 2. 断线重连后分级恢复：先恢复登录态与当前核心数据，再延迟补齐次级查询，且只触发活跃查询重拉；
// 3. 校验来自 Service Worker 通知点击的同源站内跳转地址，绝不混入访客页（/s/）或跨域链接。

export type WakeOptions = {
  minGapMs?: number
  silentMs?: number
}

export function createWakeCoalescer(opts: WakeOptions = {}) {
  const minGapMs = opts.minGapMs ?? 1500
  const silentMs = opts.silentMs ?? 20_000
  let lastTriggerAt = -Infinity

  return {
    // shouldReconnect：判断本次唤醒是否需要触发重连。
    // force=true 表示明确的网络恢复或已断线；silentForMs 表示距上次收到服务端消息经过了多久。
    shouldReconnect(args: { now: number; silentForMs: number; connected: boolean; force?: boolean; visible: boolean }): boolean {
      if (!args.visible) return false
      if (args.now - lastTriggerAt < minGapMs) return false
      if (args.force || !args.connected || args.silentForMs > silentMs) {
        lastTriggerAt = args.now
        return true
      }
      return false
    },
    reset() {
      lastTriggerAt = -Infinity
    },
  }
}

export type RecoveryWave = 1 | 2

// classifyQueryWave：将 TanStack Query 的 queryKey 分为两级恢复波次。
// Wave 1（立即）：登录态、会话列表与当前打开的详情（需求/决策/会话/时间线/讨论）、计划主列表。
// Wave 2（错峰 250ms）：其余活跃的派生视图、动态、通讯、分享、资源库、用量、设置等。
export function classifyQueryWave(queryKey: readonly unknown[]): RecoveryWave {
  const head = queryKey[0]
  if (head === 'auth' || head === 'sessions' || head === 'session-turns' || head === 'plans') return 1
  if ((head === 'requirements' || head === 'decisions' || head === 'discussions') && queryKey[1] === 'detail') return 1
  if (head === 'discussions' && queryKey[1] === 'messages') return 1
  return 2
}

// sanitizeNotificationTarget：校验来自通知点击的站内地址。
// 只接受同源站内路径，且拒绝 /s/ 访客路径与 /api/ 接口路径；无效时返回 null。
export function sanitizeNotificationTarget(rawUrl: unknown, origin: string): string | null {
  if (typeof rawUrl !== 'string' || !rawUrl.trim()) return null
  try {
    const u = new URL(rawUrl, origin)
    if (u.origin !== origin) return null
    if (u.pathname.startsWith('/s/') || u.pathname === '/s' || u.pathname.startsWith('/api/')) return null
    return `${u.pathname}${u.search}${u.hash}`
  } catch {
    return null
  }
}
