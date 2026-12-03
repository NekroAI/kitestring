// 状态和标记只来自明确的记录（R-239，设计原则第 11 条）。这里集中界面读这些字段的口径，不从文字里猜：
// - 会话在等你：只认等授权（state = waiting_approval）和提问工具在问（wait_kind = question）；对话里写的问句不算。
// - 批准 / 拒绝：读决策的 verdict；推荐选项：读 rec_option。老数据由 Hub 补列时回填过一次，这里不再兜底推。

type SessionLike = { state: string; wait_kind?: string }
type DecisionLike = { approval?: boolean; verdict?: string; rec_option?: number; options?: string[] | null }

// sessionAsk：会话此刻是否在正式地等你——permit 等你授权、question 用提问工具在问你；都不是为空。
export function sessionAsk(s: SessionLike): 'permit' | 'question' | '' {
  if (s.state === 'waiting_approval') return 'permit'
  if (s.state === 'waiting_reply' && s.wait_kind === 'question') return 'question'
  return ''
}

// approvedOf：批准类决策的结论；非批准类或还没结论时为 undefined。
export function approvedOf(d: DecisionLike): boolean | undefined {
  if (!d.approval) return undefined
  if (d.verdict === 'approved') return true
  if (d.verdict === 'rejected') return false
  return undefined
}

// recOf：推荐的是第几个选项，-1 = 没有。
export function recOf(d: DecisionLike): number {
  const i = d.rec_option ?? -1
  return i >= 0 && i < (d.options?.length ?? 0) ? i : -1
}

// verdictOf：作答时随答复带上的结论（批准类按用户点的按钮，R-239）。
export function verdictOf(scene: string, act: string): 'approved' | 'rejected' | undefined {
  if (scene !== 'approval' && scene !== 'request') return undefined
  if (act === 'pass') return 'approved'
  if (act === 'back') return 'rejected'
  return undefined
}

// bareQuestion：去掉问题开头与已关联需求重复的编号（如关联 R-478 时的「R-478：」「【R-478】」），R-480。
// 工作台各处的决策印记取标题前半句，编号开头时印记只剩「R-478」、像一条需求；需求另有自己的印记，不必重复。
export function bareQuestion(d: { question: string; requirement_code?: string }): string {
  return stripReqPrefix(d.question, d.requirement_code)
}

// stripReqPrefix：编号后要跟冒号、破折号等分隔符或空格（或编号包在括号里），「R-478、R-479 两条…」这类并列的不动；去掉后为空也不动。
function stripReqPrefix(s: string, code?: string): string {
  if (!code || !/^[A-Z]+-\d+$/.test(code)) return s
  const re = new RegExp(`^\\s*(?:[【\\[(（]\\s*${code}\\s*[】\\])）]\\s*[：:·—|｜-]?|${code}(?:\\s*[：:·—|｜-]|\\s))\\s*`)
  const rest = s.replace(re, '')
  return rest !== s && rest.trim() && !/^[、，,和与及/]/.test(rest) ? rest : s
}

// titleOf：决策的标题（R-238 / R-241）。模型生成的短标题只做缩写——用字至少七成出自原问题才用，
// 改写成别的意思的（老数据里有，如 D-714）不用，直接显示原问题。和 Hub 生成时的核对（hub/ai.go titleKeepsMeaning）同一口径。
// 开头与已关联需求重复的编号去掉（R-480，Hub store.DecisionTitle 同一口径）。
export function titleOf(d: { short_title?: string; question: string; requirement_code?: string }): string {
  const q = bareQuestion(d)
  const st = stripReqPrefix((d.short_title ?? '').trim(), d.requirement_code)
  if (!st) return q
  const seen = new Set([...d.question.toLowerCase()])
  let n = 0
  let hit = 0
  for (const ch of st.toLowerCase()) {
    if (!/[\p{L}\p{N}]/u.test(ch)) continue
    n++
    if (seen.has(ch)) hit++
  }
  return n > 0 && hit * 10 >= n * 7 ? st : q
}
