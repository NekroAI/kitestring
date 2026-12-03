// 会话显示状态与工作台归组判定（R-239 / R-483）。
// 独立在 lib/ 下，方便在工作台、会话详情、状态点与单测中共用同一套规则。

// 交班退场通知送达旧会话后，旧会话常输出一句退场说明并触发 Stop（实测 6～35 秒）；
// 宽限期内非用户输入引起的活跃时间更新不算「交班后有新动静」（R-483）。
export const RETIRED_GRACE_MS = 2 * 60 * 1000

export type SessionStateInput = {
  tool?: string
  state: string
  wait_kind?: string
  done_at?: string | null
  retired_at?: string | null
  last_active_at?: string
  last_user_input_at?: string | null
}

// isRetiredQuiet：已交出身份（retired_at 非空）且之后没有真实新动静。
// 以下任一情况视为交班后真有新动静（返回 false，照实际状态显示）：
// 1. 用户在交班后再次亲手说话（last_user_input_at > retired_at）；
// 2. 超过退场宽限期后仍处于运行中 / 后台 / 等待授权 / 等待回答。
export function isRetiredQuiet(s: SessionStateInput): boolean {
  if (!s.retired_at || s.state === 'ended') return false
  const retiredMs = Date.parse(s.retired_at)
  if (Number.isNaN(retiredMs)) return false
  if (s.last_user_input_at) {
    const inputMs = Date.parse(s.last_user_input_at)
    if (!Number.isNaN(inputMs) && inputMs > retiredMs) return false
  }
  const live = s.state === 'running' || s.state === 'background' || s.state === 'waiting_approval' || s.state === 'waiting_answer'
  if (live && s.last_active_at) {
    const activeMs = Date.parse(s.last_active_at)
    if (!Number.isNaN(activeMs) && activeMs - retiredMs > RETIRED_GRACE_MS) return false
  }
  return true
}

// displayState 把后端状态映射成界面状态（区分「待回复」和「等待回答」）：
// - 已交出身份且之后无新动静 → 'ended'（工作台归入「已结束」，不占活跃泳道、不计入运行中，R-483）；
// - 你手动标为已归档（done_at）且之后无新动静 → 'done'；
// - 等待回答只认 Hub 记下的 wait_kind === 'question'（R-239）。
export function displayState(s: SessionStateInput): string {
  if (isRetiredQuiet(s)) return 'ended'
  if (s.done_at && s.state !== 'ended' && (!s.last_active_at || s.last_active_at <= s.done_at || (s.state !== 'running' && s.state !== 'background'))) return 'done'
  if (s.state === 'waiting_reply' && s.wait_kind === 'question') return 'waiting_answer'
  return s.state
}

// isSessionEnded：工作台归入「已结束」的统一口径（真实已结束、手动已归档、或已交班且无新动静）。
export function isSessionEnded(s: SessionStateInput): boolean {
  const ds = displayState(s)
  return s.state === 'ended' || ds === 'ended' || ds === 'done'
}
