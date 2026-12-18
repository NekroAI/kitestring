// 越界操作授权请求与纸鸢开启会话停止本轮的前端纯逻辑（R-639）。

export type PermOptionLike = {
  option_id: string
  name: string
  kind: string
}

export type DecisionLike = {
  code?: string
  status?: string
  request_kind?: string
  session_key?: string
}

export type SessionLike = {
  key?: string
  auto_started?: boolean
  launch_mode?: string
  state?: string
  done_at?: string | null
  retired_at?: string | null
}

// isToolPermReq：这条决策是纸鸢开启的 agy 会话越界操作授权请求（request_kind = tool_permission）。
export const isToolPermReq = (d?: { request_kind?: string } | null) => d?.request_kind === 'tool_permission'

// findPendingToolPerm：查找指定会话当前尚未处理的越界操作授权请求，用于待处理去重和会话面板跳转。
export function findPendingToolPerm<T extends DecisionLike>(decisions: readonly T[], sessionKey?: string | null): T | undefined {
  if (!sessionKey) return undefined
  return decisions.find((d) => d.status === 'pending' && isToolPermReq(d) && d.session_key === sessionKey)
}

// shouldSuppressSessionPermit：会话处于 waiting_approval 且已有待批的 tool_permission 决策时，
// 不再在「待处理」中重复生成一条「去终端确认」的会话授权条目（R-639）。
export function shouldSuppressSessionPermit(displayState: string, decisions: readonly DecisionLike[]): boolean {
  return displayState === 'waiting_approval' && decisions.some((d) => (!d.status || d.status === 'pending') && isToolPermReq(d))
}

// canCancelSessionTurn：只有纸鸢开启（auto_started）且当前正在执行本轮或等待授权/回答的活跃会话，才提供「停止本轮」。
export function canCancelSessionTurn(s?: SessionLike | null): boolean {
  if (!s?.auto_started) return false
  if (s.launch_mode === 'rex' || s.launch_mode === 'terminal') return false
  if (s.retired_at) return false
  return s.state === 'running' || s.state === 'waiting_approval' || s.state === 'waiting_answer' || s.state === 'background'
}

export const isAllowPermOption = (o: PermOptionLike) => o.kind.startsWith('allow') || o.option_id === 'allow'
export const isRejectPermOption = (o: PermOptionLike) => o.kind.startsWith('reject') || o.option_id === 'deny'

// allowOptionsOf：返回所有可选的批准范围（如 allow_once / allow_always），优先把单次允许排在前面。
export function allowOptionsOf(options?: readonly PermOptionLike[] | null): PermOptionLike[] {
  const list = (options ?? []).filter(isAllowPermOption)
  return [...list].sort((a, b) => Number(b.kind === 'allow_once') - Number(a.kind === 'allow_once'))
}

// defaultAllowOptionId：默认选中单次允许（最安全），没有时回退到第一个允许项。
export function defaultAllowOptionId(options?: readonly PermOptionLike[] | null): string {
  const list = allowOptionsOf(options)
  return list[0]?.option_id ?? ''
}

// defaultRejectOptionId：默认选中单次拒绝。
export function defaultRejectOptionId(options?: readonly PermOptionLike[] | null): string {
  const list = (options ?? []).filter(isRejectPermOption)
  const once = list.find((o) => o.kind === 'reject_once')
  return once?.option_id ?? list[0]?.option_id ?? ''
}
