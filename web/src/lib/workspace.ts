import type { Schemas, Session } from '../api/client.ts'
import { ALL, inScope, scopeKey, scopedPath, type Scope } from './scope.ts'

// 统一会话工作区纯逻辑（R-905）：
// 1. 规范路由解析与旧参数迁移（thread / view=team / chat / session / msg / relay / unsent / tab=link）；
// 2. 会话排序、置顶、分组、重名消歧、搜索筛选与未读口径；
// 3. 轮次内部动态与工具折叠归类（绝不折叠待审批、待答复决策、受阻与需人工介入失败）；
// 4. 乐观发送按 client_request_id 幂等对齐、引用清洗、工作台返回状态与阅读锚点本地记忆。

export type Turn = Schemas['Turn']
export type TurnItem = Schemas['TurnItem']
export type QuoteRef = Schemas['QuoteRef']
export type WebDelivery = Schemas['WebDelivery']
export type DeliveryCap = Schemas['SessionDeliveryCap']

export type CommsMode = 'workspace' | 'team'

export type ParsedCommsUrl = {
  mode: CommsMode
  thread: string | null
  locate: string | null
  detailOpen: boolean
  teamSession: string | null
  teamMsg: string | null
  teamRelay: string | null
  teamUnsent: boolean
  redirectLink: boolean
  redirectProject: string | null
  needsNormalize: boolean
}

// parseCommsUrl：解析 /comms 查询串，先认规范参数再兼容旧 chat / session / msg / relay / unsent / tab=link / project。
export function parseCommsUrl(search: string): ParsedCommsUrl {
  const p = new URLSearchParams(search)
  const rawProject = p.get('project')?.trim() || null
  if (p.get('tab') === 'link') {
    return {
      mode: 'workspace',
      thread: null,
      locate: null,
      detailOpen: false,
      teamSession: null,
      teamMsg: null,
      teamRelay: null,
      teamUnsent: false,
      redirectLink: true,
      redirectProject: rawProject,
      needsNormalize: true,
    }
  }

  const rawView = p.get('view')
  const rawThread = p.get('thread')
  const rawChat = p.get('chat')
  const rawSession = p.get('session')
  const rawMsg = p.get('msg')
  const rawRelay = p.get('relay')
  const rawUnsent = p.get('unsent') === '1'
  const rawLocate = p.get('locate')
  const detailOpen = p.get('detail') === '1'

  const hasTeamSignal = rawView === 'team' || !!rawMsg || !!rawRelay || rawUnsent || !!rawChat || (!!rawSession && !rawThread)

  if (hasTeamSignal) {
    const teamSession = rawSession || (rawChat && rawChat !== 'all' ? rawChat : null)
    // 规范化条件：需要显式 view=team、不能混带 thread、旧 chat 迁为 session
    const needsNormalize = rawView !== 'team' || !!rawThread || rawChat !== null || detailOpen
    return {
      mode: 'team',
      thread: null,
      locate: null,
      detailOpen: false,
      teamSession,
      teamMsg: rawMsg,
      teamRelay: rawRelay,
      teamUnsent: rawUnsent,
      redirectLink: false,
      redirectProject: rawProject,
      needsNormalize: needsNormalize || !!rawProject,
    }
  }

  const needsNormalize = (rawView !== null && rawView !== '') || !!rawProject
  return {
    mode: 'workspace',
    thread: rawThread || null,
    locate: rawLocate || null,
    detailOpen,
    teamSession: null,
    teamMsg: null,
    teamRelay: null,
    teamUnsent: false,
    redirectLink: false,
    redirectProject: rawProject,
    needsNormalize,
  }
}

// normalizeCommsSearch：按解析结果生成规范查询串，保留无关抽屉参数（如 r / plan / a / d / bk），杜绝循环重定向和团队链接混带 thread。
export function normalizeCommsSearch(search: string): string {
  const parsed = parseCommsUrl(search)
  const src = new URLSearchParams(search)
  const out = new URLSearchParams()

  // 保留跨页抽屉参数（?s=、?r=、?plan=、?a=、?d=、?bk=、?q=、?qp=、?new=）
  for (const k of ['s', 'r', 'plan', 'a', 'd', 'bk', 'q', 'qp', 'new']) {
    const v = src.get(k)
    if (v !== null) out.set(k, v)
  }

  if (parsed.mode === 'team') {
    out.set('view', 'team')
    if (parsed.teamSession) out.set('session', parsed.teamSession)
    if (parsed.teamMsg) out.set('msg', parsed.teamMsg)
    if (parsed.teamRelay) out.set('relay', parsed.teamRelay)
    if (parsed.teamUnsent) out.set('unsent', '1')
  } else {
    if (parsed.thread) out.set('thread', parsed.thread)
    if (parsed.locate) out.set('locate', parsed.locate)
    if (parsed.detailOpen && parsed.thread) out.set('detail', '1')
  }

  const s = out.toString()
  return s ? `?${s}` : ''
}

// threadHref：生成会话工作区规范地址，使用 URLSearchParams 正确编码会话键中的冒号等特殊字符。
export function threadHref(
  scope: Scope,
  sessionKey: string,
  opts?: { projectId?: string | null; members?: readonly string[]; locate?: string; detail?: boolean },
): string {
  const targetScope = opts?.projectId && !inScope(scope, opts.projectId, opts.members) ? ALL : scope
  const q = new URLSearchParams()
  q.set('thread', sessionKey)
  if (opts?.locate) q.set('locate', opts.locate)
  if (opts?.detail) q.set('detail', '1')
  return scopedPath(targetScope, 'comms', q.toString())
}

// teamCommsHref：生成团队记录规范地址（显式 view=team，不混带 thread）。
export function teamCommsHref(scope: Scope, opts?: { session?: string; unsent?: boolean; msg?: string; relay?: string }): string {
  const q = new URLSearchParams()
  q.set('view', 'team')
  if (opts?.session) q.set('session', opts.session)
  if (opts?.unsent) q.set('unsent', '1')
  if (opts?.msg) q.set('msg', opts.msg)
  if (opts?.relay) q.set('relay', opts.relay)
  return scopedPath(scope, 'comms', q.toString())
}

// ---------- 会话列表排序、分组、筛选与消歧 ----------

export type WorkspaceFilter = {
  q: string
  device: string
  tool: string
  role: string
  status: string
}

export const EMPTY_WORKSPACE_FILTER: WorkspaceFilter = {
  q: '',
  device: '',
  tool: '',
  role: '',
  status: '',
}

export function isEndedOrArchived(s: Pick<Session, 'state' | 'done_at' | 'retired_at'>): boolean {
  return s.state === 'ended' || !!s.done_at || !!s.retired_at
}

// effectiveInteractionTime：列表「最近」排序只按有效互动时间（用户发言 / 正式答复 / 待办决策），
// 绝不被后台心跳、工具计时器或费用刷新改排；无新字段时兜底 last_active_at。
export function effectiveInteractionTime(s: Pick<Session, 'last_interaction_at' | 'last_active_at' | 'started_at'>): string {
  return s.last_interaction_at || s.last_active_at || s.started_at || ''
}

// sortWorkspaceSessions：置顶在前（按置顶时间降序），最近在后（按有效互动时间降序），同时间按会话键稳定打破平局。
// 置顶项不会在最近区重复出现。
export function splitAndSortWorkspaceSessions(list: readonly Session[]): {
  pinned: Session[]
  recent: Session[]
  history: Session[]
} {
  const pinned: Session[] = []
  const recent: Session[] = []
  const history: Session[] = []

  for (const s of list) {
    if (s.workspace_pinned) pinned.push(s)
    else if (isEndedOrArchived(s)) history.push(s)
    else recent.push(s)
  }

  const byPin = (a: Session, b: Session) =>
    (b.workspace_pinned_at ?? '').localeCompare(a.workspace_pinned_at ?? '') ||
    effectiveInteractionTime(b).localeCompare(effectiveInteractionTime(a)) ||
    a.key.localeCompare(b.key)

  const byRecent = (a: Session, b: Session) =>
    effectiveInteractionTime(b).localeCompare(effectiveInteractionTime(a)) || a.key.localeCompare(b.key)

  pinned.sort(byPin)
  recent.sort(byRecent)
  history.sort(byRecent)
  return { pinned, recent, history }
}

// stripMarkdownToPlain：把预览或提示词里的 Markdown 标记剥成干净纯文本（含被服务端截断的未闭合链接 / 粗体 / 行内代码）。
export function stripMarkdownToPlain(raw?: string | null): string {
  if (!raw) return ''
  let text = raw.replace(/\r\n/g, '\n')
  // 移除围栏代码标记行与前置系统标签行
  text = text
    .split('\n')
    .map((line) => line.replace(/^\s*```[\w#+.-]*\s*$/, '').replace(/^\s*(?:#{1,6}\s+|>\s+|[-*+]\s+(?:\[[ xX]\]\s+)?|\d+\.\s+)/, ''))
    .join(' ')
  // 图片 ![alt](url) → alt，链接 [label](url) 或截断链接 [label](file:///... → label
  text = text.replace(/!\[([^\]]*)\]\([^)]*(?:\)|$)/g, '$1')
  text = text.replace(/\[([^\]]+)\]\([^)]*(?:\)|$)/g, '$1')
  // 行内代码（含尾部被截断的单反引号）
  text = text.replace(/`([^`]*)`?/g, '$1')
  // 粗体 / 删除线（含被截断的开头 ** / ~~）
  text = text.replace(/\*\*([^*]+)\*\*/g, '$1').replace(/\*\*/g, '')
  text = text.replace(/~~([^~]+)~~/g, '$1').replace(/~~/g, '')
  text = text.replace(/(^|[\s(（【「])\*([^*\n]+)\*(?=[\s.,;:!?。，；：！？)）】」]|$)/g, '$1$2')
  text = text.replace(/(^|\s)__([^_\n]+)__(?=\s|$)/g, '$1$2')
  return text.replace(/\s+/g, ' ').trim()
}

// formatSessionPreview：侧栏 / 工作台单行预览文本清洗，杜绝原始 Markdown 语法外露。
export function formatSessionPreview(raw?: string | null): string {
  return stripMarkdownToPlain(raw)
}

const SLASH_CMD_RE = /^\/(?:goal|plan|boost|grill-me|teamwork|learn|compact|browser|schedule|swarm|help|review|fix|commit)\b\s*/i
const TRIVIAL_PROMPT_RE = /^(?:ok|okay|yes|no|y|n|1|2|继续|好的|好|行|嗯|收到|是的|是|否|可以|明白|了解|done|continue|go|lgtm)[。.!！?？]*$/i

// derivePromptTitle：零模型成本从用户首条真实指令提炼短任务标题（剥离斜杠命令、绝对路径前缀与 Markdown 标记）。
export function derivePromptTitle(raw?: string | null, maxChars = 24): string {
  if (!raw) return ''
  const lines = raw.replace(/\r\n/g, '\n').split('\n')
  let candidate = ''
  for (const rawLine of lines) {
    let line = rawLine.trim()
    if (!line || line.startsWith('```') || line.startsWith('<') || line.startsWith('[Kitestring]') || /^[-*_]{3,}$/.test(line)) {
      continue
    }
    line = line.replace(SLASH_CMD_RE, '').trim()
    line = stripMarkdownToPlain(line)
    if (!line) continue
    candidate = line
    break
  }
  if (!candidate) return ''

  // 把长本地绝对路径或 file:// 路径缩短为末尾文件/目录名，避免标题全被 /Users/... 占满
  candidate = candidate
    .replace(/file:\/\/\/[^\s"'`<>()（）]+/g, (m) => {
      const clean = m.replace(/^file:\/\//, '').replace(/#.*$/, '').replace(/\/+$/, '')
      return clean.split('/').pop() || ''
    })
    .replace(/(?:\/[A-Za-z0-9._-]+){2,}(?:\/[A-Za-z0-9._-]+)*/g, (m) => {
      const clean = m.replace(/\/+$/, '')
      return clean.split('/').pop() || clean
    })
    .replace(/[A-Za-z]:\\(?:[^\\\s"'`<>()（）]+\\)+[^\\\s"'`<>()（）]*/g, (m) => {
      const clean = m.replace(/\\+$/, '')
      return clean.split('\\').pop() || clean
    })
    .replace(/https?:\/\/[^\s)）]+/g, (m) => {
      try {
        return new URL(m).hostname.replace(/^www\./, '')
      } catch {
        return ''
      }
    })
    .replace(/\s+/g, ' ')
    .trim()

  // 去掉开头的「请在 xxx 仓库」「在 xxx 仓库」等冗余定位前缀（仅当后面仍有实质内容时）
  const strippedLoc = candidate.replace(/^(?:请)?在\s+\S+\s+(?:仓库|项目|目录)(?:中|里)?(?:完成|做|修复|排查|实现)?\s*/u, '').trim()
  if (strippedLoc.length >= 6) candidate = strippedLoc

  // 截断到首句或合适长度；若超出长度且前半句在逗号处已完整（>= 8 字），优先停在逗号前避免截出残词
  const firstSentence = candidate.split(/[。！？\n]|；(?=\S)/u)[0]?.trim() || candidate
  let picked = firstSentence.length >= 6 ? firstSentence : candidate
  if ([...picked].length > maxChars) {
    const beforeComma = picked.split(/[，,](?=\S)/u)[0]?.trim() || ''
    if ([...beforeComma].length >= 8 && [...beforeComma].length <= maxChars) {
      picked = beforeComma
    }
  }
  const cleaned = picked.replace(/[，,：:、\s]+$/u, '').trim()
  const runes = [...cleaned]
  if (runes.length <= maxChars) return cleaned
  return `${runes.slice(0, maxChars).join('').replace(/[，,：:、\s]+$/u, '')}…`
}

// isAutoDefaultSessionName：判断 s.name 是否属于后端自动填入的「目录/项目名-工具(-序号)」默认寻址代号。
export function isAutoDefaultSessionName(
  s: Pick<Session, 'name' | 'name_custom' | 'cwd' | 'project_name' | 'tool'>,
): boolean {
  if (s.name_custom) return false
  const name = s.name?.trim()
  const tool = s.tool?.trim()
  if (!name || !tool) return false
  const trimmed = name.replace(/-\d+$/, '')
  const lowerTrimmed = trimmed.toLowerCase()
  const lowerTool = tool.toLowerCase()
  if (lowerTrimmed === lowerTool) return true
  const sanitizeBase = (raw: string) =>
    [
      ...raw
        .trim()
        .replace(/[:：]/g, '-')
        .split(/\s+/)
        .filter(Boolean)
        .join('-'),
    ]
      .slice(0, 24)
      .join('')
  const cleanCwd = (s.cwd ?? '').replace(/\\/g, '/').replace(/\/+$/, '')
  const cwdBase = cleanCwd ? cleanCwd.split('/').pop() ?? '' : ''
  const cands = [sanitizeBase(cwdBase === '.' ? '' : cwdBase), sanitizeBase(s.project_name ?? '')].filter(Boolean)
  return cands.some((c) => lowerTrimmed === `${c}-${tool}`.toLowerCase())
}

// baseSessionName：会话人类可读主标题（显式自定义名 > 模型任务标题 > 一句话说明 > 关联需求 > 首条真实指令 > 摘要 > 干净兜底）。
// 系统自动生成的「项目-工具」寻址代号不再压死真实任务标题，同时保留给团队 --to 寻址兼容。
export function baseSessionName(
  s: Partial<
    Pick<
      Session,
      | 'name'
      | 'name_custom'
      | 'title'
      | 'note'
      | 'first_prompt'
      | 'last_prompt'
      | 'summary'
      | 'digest_done'
      | 'requirements'
      | 'project_name'
      | 'cwd'
      | 'tool'
      | 'key'
    >
  >,
): string {
  const rawName = s.name?.trim() || ''
  const autoName =
    rawName !== '' &&
    isAutoDefaultSessionName({
      name: rawName,
      name_custom: s.name_custom,
      cwd: s.cwd ?? '',
      project_name: s.project_name,
      tool: s.tool ?? '',
    })

  // 1. 人工或代理显式指定的自定义名永远最高优先级
  if (rawName && !autoName) return rawName

  // 2. 模型生成的中文任务标题
  if (s.title?.trim()) return s.title.trim()

  // 3. 显式说明（note）
  if (s.note?.trim()) return stripMarkdownToPlain(s.note)

  // 4. 关联的活动需求（优先未完成需求）
  const reqs = s.requirements ?? []
  const activeReq = reqs.find((r) => r.status !== 'done' && r.status !== 'shelved') ?? reqs[0]
  if (activeReq?.title?.trim()) {
    return activeReq.code ? `${activeReq.code} ${activeReq.title.trim()}` : activeReq.title.trim()
  }

  // 5. 首条真实用户提问提炼的任务短标题（不随末句「继续 / 好的」漂移）
  const fromFirst = derivePromptTitle(s.first_prompt)
  if (fromFirst && !TRIVIAL_PROMPT_RE.test(fromFirst)) return fromFirst

  // 6. 进展摘要 / 本轮要点
  const fromSummary = derivePromptTitle(s.summary || s.digest_done)
  if (fromSummary) return fromSummary

  // 7. 最近提问（排除纯「继续 / ok」类短词）
  const fromLast = derivePromptTitle(s.last_prompt)
  if (fromLast && !TRIVIAL_PROMPT_RE.test(fromLast)) return fromLast
  if (fromFirst) return fromFirst
  if (fromLast) return fromLast

  // 8. 空会话干净兜底（优先项目名或目录末段，不再默认展示 project-harness 拼接词）
  if (s.project_name?.trim()) return s.project_name.trim()
  const tail = s.cwd ? s.cwd.replace(/\\/g, '/').replace(/\/+$/, '').split('/').pop() : ''
  return tail || rawName || s.key || ''
}

// sessionHandle：返回会话的寻址代号（如 kitestring-codex-2），仅当与主标题不同时用于详情/提示露出。
export function sessionHandle(
  s: Partial<
    Pick<
      Session,
      | 'name'
      | 'name_custom'
      | 'title'
      | 'note'
      | 'first_prompt'
      | 'last_prompt'
      | 'summary'
      | 'digest_done'
      | 'requirements'
      | 'project_name'
      | 'cwd'
      | 'tool'
      | 'key'
    >
  >,
): string {
  const rawName = s.name?.trim() || ''
  if (!rawName) return ''
  const shown = baseSessionName(s)
  return rawName !== shown ? rawName : ''
}

export function titleContainsRole(title: string, roleLabel: string): boolean {
  const r = roleLabel.trim()
  return !!r && title.includes(r)
}

export type SessionDisambig = {
  /** 完整可读消歧文案（instanceTag 与 contextLabel 用 · 连接），保持对外兼容。 */
  label: string
  /** 无碰撞的最短唯一实例短码（如 #a1b2、末四位碰撞自动扩位为 #2abcd），仅同设备/项目/工具仍碰撞时非空（#23）。 */
  instanceTag: string
  /** A5：所有重名会话组保证非空且两两不同的短区分标识（优先最小唯一设备/项目后缀或 #短码），顶栏/侧栏/输入区均 shrink-0 永不截断。 */
  uniqueBadge: string
  /** 可按宽度优雅截断的辅助区分上下文（设备 / 项目 / 工具）。 */
  contextLabel: string
}

// buildShortestUniqueDifferentiator：为一组互异字符串生成简短、直观且两两不同的唯一差异标签（A5 / V3 #07）。
// 例如 ["研发机房节点-上海-01", "研发机房节点-上海-02"] → ["上海-01", "上海-02"]；
// ["北京生产机房核心节点服务器", "上海生产机房核心节点服务器"] → ["北京", "上海"]；
// 若差异本身仍过长（超过预算），由调用方退回校验过的唯一实例短码（#xxxx），绝不把会话标题挤成零宽。
export function buildShortestUniqueDifferentiator(values: readonly string[]): string[] {
  if (values.length <= 1) return [...values]
  const trimmed = values.map((v) => v.trim())
  const MAX_COMPACT = 10
  if (trimmed.every((v) => v.length > 0 && v.length <= MAX_COMPACT) && new Set(trimmed).size === trimmed.length) {
    return trimmed
  }

  // 1. 计算公共前缀（LCP）与公共后缀（LCS）
  let lcp = trimmed[0].length
  for (let i = 1; i < trimmed.length; i++) {
    const a = trimmed[0]
    const b = trimmed[i]
    let j = 0
    const lim = Math.min(lcp, b.length)
    while (j < lim && a[j] === b[j]) j++
    lcp = j
  }
  let lcs = trimmed[0].length - lcp
  for (let i = 1; i < trimmed.length; i++) {
    const a = trimmed[0]
    const b = trimmed[i]
    let j = 0
    const lim = Math.min(lcs, b.length - lcp)
    while (j < lim && a[a.length - 1 - j] === b[b.length - 1 - j]) j++
    lcs = j
  }

  const seps = new Set(['-', '_', '/', ' ', ':', '·'])
  const collectCandidates = (startIdx: number, trimSuffix = 0): string[] =>
    trimmed.map((v) => {
      const endIdx = trimSuffix > 0 ? Math.max(startIdx, v.length - trimSuffix) : v.length
      let s = v.slice(Math.max(0, startIdx), endIdx).replace(/^[-_/\s:·]+|[-_/\s:·]+$/g, '')
      if (!s) s = v.slice(0, Math.min(8, v.length))
      return s
    })

  // 2. 优先尝试“去共同后缀”提取开头差异（覆盖“北京生产机房… / 上海生产机房…”场景）
  if (lcs >= 2) {
    const headDiff = collectCandidates(0, lcs)
    if (
      headDiff.every((c) => c.length >= 1 && c.length <= MAX_COMPACT) &&
      new Set(headDiff).size === headDiff.length
    ) {
      return headDiff
    }
    // 若同时存在共同前缀与共同后缀，提取中段差异
    if (lcp >= 1) {
      const midDiff = collectCandidates(lcp, lcs)
      if (
        midDiff.every((c) => c.length >= 1 && c.length <= MAX_COMPACT) &&
        new Set(midDiff).size === midDiff.length
      ) {
        return midDiff
      }
    }
  }

  // 3. 优先从公共前缀前的分隔符起截；若末段仅为纯数字（如 01/02）则优先向前多保留一层语义段（如「上海-01 / 上海-02」）
  const sepPositions: number[] = []
  for (let i = lcp - 1; i >= 0; i--) {
    if (seps.has(trimmed[0][i])) sepPositions.push(i + 1)
  }

  let numericFallback: string[] | null = null
  for (const pos of sepPositions) {
    const cands = collectCandidates(pos)
    const maxLen = Math.max(...cands.map((c) => c.length))
    if (cands.every((c) => c.length >= 2) && maxLen <= MAX_COMPACT && new Set(cands).size === cands.length) {
      if (cands.every((c) => /^\d+$/.test(c))) {
        if (!numericFallback) numericFallback = cands
        continue
      }
      return cands
    }
  }
  if (numericFallback) return numericFallback

  // 4. 尝试有界前缀截取或从公共前缀处略向左退截取（上限 MAX_COMPACT）
  const headPrefix = trimmed.map((v) => v.slice(0, MAX_COMPACT))
  if (headPrefix.every((c) => c.length > 0) && new Set(headPrefix).size === headPrefix.length) {
    return headPrefix
  }

  const backStart = Math.max(0, lcp - 2)
  const fallback = collectCandidates(backStart).map((c) => (c.length > MAX_COMPACT ? c.slice(-MAX_COMPACT) : c))
  if (fallback.every((c) => c.length > 0) && new Set(fallback).size === fallback.length) {
    return fallback
  }

  return trimmed
}

function normalizedInstanceSource(s: Pick<Session, 'session_id' | 'key'>, useKey = false): string {
  if (useKey) {
    const clean = (s.key || '').replace(/[^a-zA-Z0-9]/g, '')
    return clean || s.key || ''
  }
  const raw = (s.session_id || s.key || '').replace(/^[^:]+:/, '')
  const clean = raw.replace(/[^a-zA-Z0-9]/g, '')
  return clean || raw || s.key || ''
}

// buildUniqueInstanceTags：为同一重名分组生成无碰撞的最短唯一实例短码（默认 4 位，碰撞自动扩位，仍撞则退回含 tool 前缀的 key）。
export function buildUniqueInstanceTags(colliding: readonly Pick<Session, 'session_id' | 'key'>[]): Map<string, string> {
  const out = new Map<string, string>()
  if (!colliding.length) return out

  const trySources = (useKey: boolean): boolean => {
    const sources = colliding.map((s) => ({ key: s.key, src: normalizedInstanceSource(s, useKey) }))
    const maxLen = Math.max(4, ...sources.map((x) => x.src.length))
    for (let len = 4; len <= maxLen; len++) {
      const seen = new Set<string>()
      let ok = true
      for (const { src } of sources) {
        const tag = src.slice(-len)
        if (seen.has(tag)) {
          ok = false
          break
        }
        seen.add(tag)
      }
      if (ok) {
        for (const { key, src } of sources) {
          out.set(key, `#${src.slice(-len)}`)
        }
        return true
      }
    }
    return false
  }

  if (trySources(false) || trySources(true)) return out
  for (const s of colliding) {
    out.set(s.key, `#${s.key}`)
  }
  return out
}

function disambiguateGroup(group: readonly Session[]): Map<string, SessionDisambig> {
  const out = new Map<string, SessionDisambig>()
  if (group.length <= 1) {
    if (group.length === 1) out.set(group[0].key, { label: '', instanceTag: '', uniqueBadge: '', contextLabel: '' })
    return out
  }

  const devCounts = new Map<string, number>()
  const projCounts = new Map<string, number>()
  const devProjCounts = new Map<string, number>()
  const devProjToolCounts = new Map<string, number>()
  for (const s of group) {
    const dev = s.device_name || ''
    const proj = s.project_name || ''
    const tool = s.tool || ''
    devCounts.set(dev, (devCounts.get(dev) ?? 0) + 1)
    projCounts.set(proj, (projCounts.get(proj) ?? 0) + 1)
    const dp = `${dev}\0${proj}`
    devProjCounts.set(dp, (devProjCounts.get(dp) ?? 0) + 1)
    const dpt = `${dp}\0${tool}`
    devProjToolCounts.set(dpt, (devProjToolCounts.get(dpt) ?? 0) + 1)
  }
  const multiDev = devCounts.size > 1
  const multiProj = projCounts.size > 1
  const toolSet = new Set(group.map((s) => s.tool || ''))
  const multiTool = toolSet.size > 1
  const baseLabels = new Map<string, string>()
  const byBaseLabel = new Map<string, Session[]>()

  for (const s of group) {
    const dev = s.device_name || ''
    const proj = s.project_name || ''
    const tool = s.tool || ''
    const dp = `${dev}\0${proj}`
    const dpt = `${dp}\0${tool}`
    let label = ''
    if (dev && (devCounts.get(dev) ?? 0) === 1) {
      label = dev
    } else if (proj && (projCounts.get(proj) ?? 0) === 1 && !multiDev) {
      label = proj
    } else if (proj && (devProjCounts.get(dp) ?? 0) === 1) {
      // 设备放前面，优先让设备差异不被长项目名挤出屏幕（A5）
      label = [multiDev ? dev : '', multiProj ? proj : ''].filter(Boolean).join(' · ') || dev || proj
    } else if ((devProjToolCounts.get(dpt) ?? 0) === 1) {
      label = [multiDev ? dev : '', multiProj ? proj : '', multiTool ? tool : ''].filter(Boolean).join(' · ') || tool || dev
    } else {
      label = [multiDev ? dev : '', multiProj ? proj : '', multiTool ? tool : ''].filter(Boolean).join(' · ')
    }
    baseLabels.set(s.key, label)
    const bucket = byBaseLabel.get(label)
    if (bucket) bucket.push(s)
    else byBaseLabel.set(label, [s])
  }

  const uniqueSingles: Session[] = []
  for (const [base, bucket] of byBaseLabel) {
    if (bucket.length === 1 && base) uniqueSingles.push(bucket[0])
  }
  const singleBadges = new Map<string, string>()
  if (uniqueSingles.length > 0) {
    const rawBases = uniqueSingles.map((s) => baseLabels.get(s.key) || '')
    const shortList = buildShortestUniqueDifferentiator(rawBases)
    uniqueSingles.forEach((s, idx) => {
      singleBadges.set(s.key, shortList[idx] || rawBases[idx])
    })
  }

  for (const [base, bucket] of byBaseLabel) {
    if (bucket.length > 1 || !base) {
      const tags = buildUniqueInstanceTags(bucket)
      for (const s of bucket) {
        const instanceTag = tags.get(s.key) ?? `#${normalizedInstanceSource(s).slice(-4)}`
        const label = base ? `${instanceTag} · ${base}` : instanceTag
        out.set(s.key, { label, instanceTag, uniqueBadge: instanceTag, contextLabel: base })
      }
    } else {
      const s = bucket[0]
      const uniqueBadge = singleBadges.get(s.key) || base
      out.set(s.key, { label: base, instanceTag: '', uniqueBadge, contextLabel: base })
    }
  }

  // 兜底核验：保证同组所有 uniqueBadge 非空、两两互异，且不超过紧凑宽度预算（超宽时退回唯一实例短码 #xxxx，V3 #07）
  const badgeCount = new Map<string, number>()
  for (const v of out.values()) {
    badgeCount.set(v.uniqueBadge, (badgeCount.get(v.uniqueBadge) ?? 0) + 1)
  }
  const hasCollisionOrOverlong = [...out.values()].some(
    (v) => !v.uniqueBadge || (badgeCount.get(v.uniqueBadge) ?? 0) > 1 || v.uniqueBadge.length > 10,
  )
  if (hasCollisionOrOverlong) {
    const fallbackTags = buildUniqueInstanceTags(group)
    for (const s of group) {
      const cur = out.get(s.key)!
      if ((badgeCount.get(cur.uniqueBadge) ?? 0) > 1 || !cur.uniqueBadge || cur.uniqueBadge.length > 10) {
        const tag = fallbackTags.get(s.key) ?? `#${normalizedInstanceSource(s).slice(-4)}`
        out.set(s.key, { ...cur, instanceTag: cur.instanceTag || tag, uniqueBadge: tag })
      }
    }
  }

  return out
}

// disambiguateSessionIdentities：按授权范围全量列表生成结构化消歧信息（#23）：
// - 活跃会话仅在活跃会话之间消歧，避免折叠历史中的无关归档会话污染活跃标签；
// - 历史归档会话按全量集合消歧，打开历史时仍可与同名活跃/历史实例明确区分；
// - 同项目/设备/工具仍重名时生成无碰撞最短唯一实例短码（末四位碰撞自动扩位）。
export function disambiguateSessionIdentities(list: readonly Session[]): Map<string, SessionDisambig> {
  const active: Session[] = []
  const history: Session[] = []
  for (const s of list) {
    if (isEndedOrArchived(s)) history.push(s)
    else active.push(s)
  }

  const out = new Map<string, SessionDisambig>()

  const activeByName = new Map<string, Session[]>()
  for (const s of active) {
    const base = baseSessionName(s)
    const arr = activeByName.get(base)
    if (arr) arr.push(s)
    else activeByName.set(base, [s])
  }
  for (const [, group] of activeByName) {
    for (const [k, v] of disambiguateGroup(group)) out.set(k, v)
  }

  if (history.length > 0) {
    const allByName = new Map<string, Session[]>()
    for (const s of list) {
      const base = baseSessionName(s)
      const arr = allByName.get(base)
      if (arr) arr.push(s)
      else allByName.set(base, [s])
    }
    for (const [, group] of allByName) {
      const resolved = disambiguateGroup(group)
      for (const s of group) {
        if (isEndedOrArchived(s)) {
          out.set(s.key, resolved.get(s.key) ?? { label: '', instanceTag: '', uniqueBadge: '', contextLabel: '' })
        }
      }
    }
  }

  return out
}

// disambiguateSessionNames：兼容包装，返回每个会话的完整可读消歧文案。
export function disambiguateSessionNames(list: readonly Session[]): Map<string, string> {
  const detailed = disambiguateSessionIdentities(list)
  const out = new Map<string, string>()
  for (const [k, v] of detailed) out.set(k, v.label)
  return out
}

// dedupeCapReason：过滤与 cap.label 完全重复或仅加状态词前缀的可达性说明，避免详情区连续重复两行相同文案（U6）。
const TRIVIAL_STATE_PREFIXES = new Set(['运行中', '待命', '空闲', '已结束', '已下线', '已停下', '已交接', '后台运行'])
export function dedupeCapReason(label?: string | null, reason?: string | null, stateLabel?: string | null): string {
  const r = (reason ?? '').trim()
  const l = (label ?? '').trim()
  if (!r) return ''
  if (!l) return r
  const norm = (v: string) => v.replace(/[，。；、,.\s]+/g, '')
  const nr = norm(r)
  const nl = norm(l)
  if (!nr || nr === nl) return ''
  if (r.endsWith(l)) {
    const prefix = r.slice(0, r.length - l.length).replace(/[，。；、,.\s]+$/g, '').trim()
    if (!prefix || prefix === (stateLabel ?? '').trim() || TRIVIAL_STATE_PREFIXES.has(prefix)) {
      return ''
    }
  }
  return r
}

export function sessionHasDirectPending(s: Pick<Session, 'state' | 'wait_kind' | 'pending_decisions'>): boolean {
  return (
    s.state === 'waiting_approval' ||
    s.state === 'waiting_answer' ||
    s.wait_kind === 'approval' ||
    s.wait_kind === 'question' ||
    (s.pending_decisions ?? 0) > 0
  )
}

export function sessionUnreadCount(s: Pick<Session, 'unread_count'>): number {
  return Math.max(0, s.unread_count ?? 0)
}

export function workspaceStatusBucket(s: Session): string {
  if (sessionHasDirectPending(s)) return 'pending'
  if (s.state === 'running' || s.state === 'background') return 'running'
  if (s.parked) return 'parked'
  if (s.state === 'ended' || s.retired_at || s.done_at) return 'ended'
  if (s.state === 'lost' || s.offline_at) return 'offline'
  return 'idle'
}

export function matchesWorkspaceFilter(s: Session, f: WorkspaceFilter, roleLabel?: string): boolean {
  if (f.device && s.device_id !== f.device && s.device_name !== f.device) return false
  if (f.tool && s.tool !== f.tool) return false
  if (f.role) {
    if (f.role === 'none' ? !!s.role : s.role !== f.role) return false
  }
  if (f.status && workspaceStatusBucket(s) !== f.status) return false
  const kw = f.q.trim().toLowerCase()
  if (!kw) return true
  const hay = [
    baseSessionName(s),
    s.name,
    s.title,
    s.note,
    s.first_prompt,
    s.project_name,
    s.role,
    roleLabel,
    s.device_name,
    s.tool,
    s.model,
    s.key,
    s.last_preview,
    s.summary,
  ]
  return hay.some((v) => !!v && v.toLowerCase().includes(kw))
}

export function groupSessionsByProject(list: readonly Session[]): { projectId: string; projectName: string; items: Session[] }[] {
  const map = new Map<string, { projectId: string; projectName: string; items: Session[] }>()
  for (const s of list) {
    const pid = s.project_id || '_none'
    let g = map.get(pid)
    if (!g) {
      g = { projectId: pid, projectName: s.project_name || '', items: [] }
      map.set(pid, g)
    }
    g.items.push(s)
  }
  return [...map.values()]
}

// ---------- 轮次内部动态折叠与分类 ----------

export type ClassifiedTurn = {
  webInputs: TurnItem[]
  urgentItems: TurnItem[]
  internalInbox: TurnItem[]
  internalActions: TurnItem[]
  internalTotal: number
  internalHighlight: string
  toolCount: number
}

// isUrgentTurnItem：审批、待答复决策、提问、受阻状态与需人工介入的关键节点绝不折叠（R-905 §4 / §9.1）。
export function isUrgentTurnItem(it: TurnItem): boolean {
  if (it.kind === 'ask') return true
  if (it.kind === 'raise' && it.dec_status === 'pending' && !it.note) return true
  if (it.kind === 'status' && (it.to === 'blocked' || it.to === 'review')) return true
  if (it.kind === 'stop_by' || it.kind === 'ended') return true
  if (it.kind === 'handoff' || it.kind === 'takeover') return true
  return false
}

export function classifyTurn(x: Turn): ClassifiedTurn {
  const inbox = x.inbox ?? []
  const webInputs = inbox.filter((i) => i.web)
  const internalInbox = inbox.filter((i) => !i.web)
  const items = x.items ?? []
  const urgentItems: TurnItem[] = []
  const internalActions: TurnItem[] = []
  for (const it of items) {
    if (isUrgentTurnItem(it)) urgentItems.push(it)
    else internalActions.push(it)
  }

  const internalTotal = internalInbox.length + internalActions.length
  const firstMeaningful =
    internalInbox.find((i) => i.req || i.dec || i.text) ??
    internalActions.find((i) => i.req || i.dec || i.text)
  let internalHighlight = ''
  if (firstMeaningful) {
    const code = firstMeaningful.req || firstMeaningful.dec || ''
    const line = (firstMeaningful.text ?? '').trim().split('\n')[0] ?? ''
    const snippet = line.length > 42 ? `${line.slice(0, 42)}…` : line
    internalHighlight = [code, snippet].filter(Boolean).join(' ')
  }

  return {
    webInputs,
    urgentItems,
    internalInbox,
    internalActions,
    internalTotal,
    internalHighlight,
    toolCount: x.tools?.n ?? 0,
  }
}

export type TurnProcessEntry =
  | {
      id: string
      kind: 'tool'
      at: string
      sortMs: number
      order: number
      tool: Schemas['ToolCall']
    }
  | {
      id: string
      kind: 'inbox'
      at: string
      sortMs: number
      order: number
      item: TurnItem
    }
  | {
      id: string
      kind: 'action'
      at: string
      sortMs: number
      order: number
      item: TurnItem
    }

const PROCESS_KIND_RANK: Record<TurnProcessEntry['kind'], number> = {
  inbox: 0,
  tool: 1,
  action: 2,
}

function parseSortMs(iso?: string | null): number {
  if (!iso) return Number.POSITIVE_INFINITY
  const ms = Date.parse(iso)
  return Number.isFinite(ms) ? ms : Number.POSITIVE_INFINITY
}

// buildTurnProcessEntries：将本轮工具调用、内部 inbox 与非紧急动作合入同一时间序列，
// 按实际时间升序稳定混排（同毫秒按 inbox → tool → action，同类别按原序号保序，缺时间沉底不破坏排序稳定性，R-905 §10）。
export function buildTurnProcessEntries(x: Turn, classified?: ClassifiedTurn): TurnProcessEntry[] {
  const c = classified ?? classifyTurn(x)
  const entries: TurnProcessEntry[] = []

  c.internalInbox.forEach((item, idx) => {
    const at = item.delivered_at || item.at || ''
    entries.push({
      id: item.id,
      kind: 'inbox',
      at,
      sortMs: parseSortMs(at),
      order: idx,
      item,
    })
  })

  ;(x.tools?.list ?? []).forEach((tool, idx) => {
    const at = tool.at || ''
    entries.push({
      id: `tool:${idx}:${at}:${tool.name}`,
      kind: 'tool',
      at,
      sortMs: parseSortMs(at),
      order: idx,
      tool,
    })
  })

  c.internalActions.forEach((item, idx) => {
    const at = item.at || ''
    entries.push({
      id: item.id,
      kind: 'action',
      at,
      sortMs: parseSortMs(at),
      order: idx,
      item,
    })
  })

  entries.sort((a, b) => {
    if (a.sortMs !== b.sortMs) return a.sortMs - b.sortMs
    if (a.kind !== b.kind) return PROCESS_KIND_RANK[a.kind] - PROCESS_KIND_RANK[b.kind]
    if (a.kind === 'inbox' && b.kind === 'inbox') {
      const aOrig = parseSortMs(a.item.at)
      const bOrig = parseSortMs(b.item.at)
      if (aOrig !== bOrig) return aOrig - bOrig
    }
    return a.order - b.order
  })

  return entries
}

export function turnMatchesSearch(x: Turn, q: string): { matched: boolean; inInternal: boolean; inTools: boolean } {
  const kw = q.trim().toLowerCase()
  if (!kw) return { matched: false, inInternal: false, inTools: false }
  const c = classifyTurn(x)
  const has = (s?: string | null) => !!s && s.toLowerCase().includes(kw)

  const inMain =
    has(x.prompt) ||
    has(x.reply) ||
    (x.messages ?? []).some((m) => has(m.text)) ||
    c.webInputs.some((m) => has(m.text) || has(m.quote?.preview)) ||
    (x.notes ?? []).some((n) => has(n.text)) ||
    c.urgentItems.some((it) => has(it.text) || has(it.req) || has(it.dec) || has(it.req_title) || has(it.dec_title))

  const inInternal =
    c.internalInbox.some((it) => has(it.text) || has(it.req) || has(it.dec) || has(it.peer)) ||
    c.internalActions.some((it) => has(it.text) || has(it.req) || has(it.dec) || has(it.peer))

  const inAfter = (x.after ?? []).some(
    (it) => has(it.text) || has(it.req) || has(it.dec) || has(it.req_title) || has(it.dec_title) || has(it.peer),
  )

  const inTools =
    (x.tools?.list ?? []).some((c) => has(c.name) || has(c.brief)) ||
    (x.after_tools?.list ?? []).some((c) => has(c.name) || has(c.brief))

  return { matched: inMain || inInternal || inAfter || inTools, inInternal: inInternal || inAfter, inTools }
}

// ---------- 乐观发送对齐（严格按 client_request_id / serverId，绝不按文本去重，#04/#05） ----------

export type OptimisticSend = {
  clientRequestId: string
  sessionKey: string
  text: string
  files: Schemas['FileRef'][]
  quote?: QuoteRef
  at: string
  state: 'sending' | 'confirmed' | 'unknown' | 'failed'
  serverId?: string
  delivery?: WebDelivery
  error?: string
}

export function isTimeoutOrNetworkError(err: unknown): boolean {
  const msg = err instanceof Error ? err.message : ''
  return (
    err instanceof DOMException ||
    (err instanceof TypeError && /fetch|network|load failed/i.test(msg)) ||
    /timeout|abort|timed out|network|超时|网络/i.test(msg)
  )
}

export function findMatchedOptimisticIds(
  optimistic: readonly OptimisticSend[],
  serverTurns: readonly Turn[],
  serverPending: readonly TurnItem[],
): string[] {
  if (!optimistic.length) return []
  const confirmedReqIds = new Set<string>()
  const confirmedIds = new Set<string>()
  for (const p of serverPending) {
    if (p.id) confirmedIds.add(p.id)
    if (p.client_request_id) confirmedReqIds.add(p.client_request_id)
  }
  for (const turn of serverTurns) {
    for (const m of turn.inbox ?? []) {
      if (m.id) confirmedIds.add(m.id)
      if (m.client_request_id) confirmedReqIds.add(m.client_request_id)
    }
  }
  const matched: string[] = []
  for (const o of optimistic) {
    if (confirmedReqIds.has(o.clientRequestId) || (o.serverId && confirmedIds.has(o.serverId))) {
      matched.push(o.clientRequestId)
    }
  }
  return matched
}

export function reconcileOptimisticSends(
  optimistic: readonly OptimisticSend[],
  serverTurns: readonly Turn[],
  serverPending: readonly TurnItem[],
): OptimisticSend[] {
  if (!optimistic.length) return []
  const matched = new Set(findMatchedOptimisticIds(optimistic, serverTurns, serverPending))
  return optimistic.filter((o) => !matched.has(o.clientRequestId))
}

// applySessionPreviewUpdate：按解析后的时间戳原子联动更新侧栏预览与最近互动时间，
// 防止乱序补到的较旧 final 用旧正文覆盖新时间（#22）。
export function applySessionPreviewUpdate<
  T extends { last_preview?: string; last_preview_kind?: string; last_interaction_at?: string; last_active_at?: string },
>(cur: T, preview: string, atIso?: string): T {
  const cleanPreview = preview.trim()
  if (!cleanPreview) return cur
  const nextMs = atIso ? Date.parse(atIso) : Number.NaN
  const curRef = cur.last_interaction_at || cur.last_active_at || ''
  const curMs = curRef ? Date.parse(curRef) : Number.NaN

  if (Number.isFinite(curMs)) {
    if (!Number.isFinite(nextMs) || nextMs < curMs) {
      return cur
    }
  }

  return {
    ...cur,
    last_preview: cleanPreview,
    last_preview_kind: 'reply',
    last_interaction_at: Number.isFinite(nextMs) ? atIso : cur.last_interaction_at,
  }
}

// ---------- 会话日期分隔与带时区完整时间（#25） ----------

const pad2 = (n: number) => String(n).padStart(2, '0')

export function localDateKey(iso?: string | null): string {
  if (!iso) return ''
  const ms = Date.parse(iso)
  if (!Number.isFinite(ms)) return ''
  const d = new Date(ms)
  return `${d.getFullYear()}-${d.getMonth() + 1}-${d.getDate()}`
}

export function localClockHM(iso?: string | null): string {
  if (!iso) return ''
  const ms = Date.parse(iso)
  if (!Number.isFinite(ms)) return ''
  const d = new Date(ms)
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}`
}

export function formatDateDividerLabel(iso: string, now: number = Date.now()): string {
  const ms = Date.parse(iso)
  if (!Number.isFinite(ms)) return ''
  const d = new Date(ms)
  const cur = new Date(now)
  const startOf = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime()
  const diffDays = Math.round((startOf(cur) - startOf(d)) / 86_400_000)
  if (diffDays === 0) return '今天'
  if (diffDays === 1) return '昨天'
  const md = `${d.getMonth() + 1} 月 ${d.getDate()} 日`
  return d.getFullYear() === cur.getFullYear() ? md : `${d.getFullYear()} 年 ${md}`
}

export function formatFullTimestampWithZone(iso?: string | null): string {
  if (!iso) return ''
  const ms = Date.parse(iso)
  if (!Number.isFinite(ms)) return ''
  const d = new Date(ms)
  const offsetMin = -d.getTimezoneOffset()
  const sign = offsetMin >= 0 ? '+' : '-'
  const absMin = Math.abs(offsetMin)
  const oh = pad2(Math.floor(absMin / 60))
  const om = pad2(absMin % 60)
  const tz = om === '00' ? `GMT${sign}${Number(oh)}` : `GMT${sign}${oh}:${om}`
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())} (${tz})`
}

// sanitizeClientQuote：引用回复清洗（截断至 280 字，过滤内部提示与凭据命令，R-905 §4）。
const QUOTE_MAX = 280
export function sanitizeClientQuote(q: QuoteRef | null | undefined): QuoteRef | null {
  if (!q) return null
  const lines = q.preview
    .replace(/\r\n/g, '\n')
    .split('\n')
    .map((l) => l.trim())
    .filter((l) => l && !l.startsWith('[Kitestring]') && !l.includes('ks secret'))
  const merged = lines.join(' ').trim()
  if (!merged) return null
  const chars = [...merged]
  const preview = chars.length > QUOTE_MAX ? `${chars.slice(0, QUOTE_MAX).join('')}…` : merged
  const role = q.role === 'user' || q.role === 'assistant' ? q.role : ''
  return { id: q.id.trim(), role, preview }
}

// makeClientRequestId：生成单次发送意图的稳定请求标识。
export function makeClientRequestId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return `web-${crypto.randomUUID()}`
  }
  return `web-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
}

// ---------- 本地浏览器持久化（按登录主体隔离，绝不跨账号泄露） ----------

const PRINCIPAL_PREFIX = 'ks.ws.v1.owner'

function safeStorage(): Storage | null {
  try {
    return window.localStorage
  } catch {
    return null
  }
}

export function readLastThread(scope: Scope, storage: Storage | null = safeStorage()): string | null {
  if (!storage) return null
  try {
    return storage.getItem(`${PRINCIPAL_PREFIX}.lastThread.${scopeKey(scope)}`) || null
  } catch {
    return null
  }
}

export function saveLastThread(scope: Scope, key: string, storage: Storage | null = safeStorage()): void {
  if (!storage || !key) return
  try {
    storage.setItem(`${PRINCIPAL_PREFIX}.lastThread.${scopeKey(scope)}`, key)
  } catch {
    // 忽略配额错误
  }
}

export type ThreadScrollMemory = {
  atBottom: boolean
  entryId?: string
  offsetTop?: number
  scrollTop: number
  savedAt: number
}

export function readThreadScroll(sessionKey: string, storage: Storage | null = safeStorage()): ThreadScrollMemory | null {
  if (!storage || !sessionKey) return null
  try {
    const raw = storage.getItem(`${PRINCIPAL_PREFIX}.scroll.${sessionKey}`)
    if (!raw) return null
    const parsed = JSON.parse(raw) as ThreadScrollMemory
    if (typeof parsed.scrollTop !== 'number') return null
    return parsed
  } catch {
    return null
  }
}

export function saveThreadScroll(sessionKey: string, mem: ThreadScrollMemory, storage: Storage | null = safeStorage()): void {
  if (!storage || !sessionKey) return
  try {
    storage.setItem(`${PRINCIPAL_PREFIX}.scroll.${sessionKey}`, JSON.stringify(mem))
  } catch {
    // 忽略配额错误
  }
}

export type WorkbenchReturnState = {
  q: string
  zoom: string
  showOlder: boolean
  tab: string
  scrollTop: number
  anchorKey?: string
  anchorOffset?: number
  savedAt: number
}

export function readWorkbenchReturnState(scope: Scope, storage: Storage | null = safeStorage()): WorkbenchReturnState | null {
  if (!storage) return null
  try {
    const raw = storage.getItem(`${PRINCIPAL_PREFIX}.wb.${scopeKey(scope)}`)
    if (!raw) return null
    const parsed = JSON.parse(raw) as WorkbenchReturnState
    if (typeof parsed.scrollTop !== 'number') return null
    return parsed
  } catch {
    return null
  }
}

export function saveWorkbenchReturnState(scope: Scope, state: WorkbenchReturnState, storage: Storage | null = safeStorage()): void {
  if (!storage) return
  try {
    storage.setItem(`${PRINCIPAL_PREFIX}.wb.${scopeKey(scope)}`, JSON.stringify(state))
  } catch {
    // 忽略配额错误
  }
}

export function clearWorkspaceBrowserState(storage: Storage | null = safeStorage()): void {
  if (!storage) return
  try {
    const keys: string[] = []
    for (let i = 0; i < storage.length; i++) {
      const k = storage.key(i)
      if (k && k.startsWith(PRINCIPAL_PREFIX)) keys.push(k)
    }
    for (const k of keys) storage.removeItem(k)
  } catch {
    // 忽略存储异常
  }
}

// ---------- 第二轮交互精修纯逻辑（R-905 §10）：图标语义、离线判定、输入区提示与真实耗时 ----------

export type DeliveryIconKind =
  | 'spinner'
  | 'clock'
  | 'check'
  | 'double_check'
  | 'unknown'
  | 'failed'
  | 'expired'
  | 'cancelled'
  | 'terminal'

export type DeliveryVisual = {
  icon: DeliveryIconKind
  stageKey: string
  tone: 'muted' | 'wait' | 'run' | 'danger'
  actionable: boolean
}

// resolveDeliveryVisual：严格遵循 §10 状态图标语义——
// 发送中短暂旋转、排队/暂存静态琥珀时钟、确认送入单勾、确认开始处理/已回复双勾、未知与失败单独表示。
export function resolveDeliveryVisual(
  d?: WebDelivery | null,
  optimistic?: OptimisticSend['state'],
  web?: boolean,
): DeliveryVisual {
  if (optimistic === 'sending') {
    return { icon: 'spinner', stageKey: 'sending', tone: 'muted', actionable: false }
  }
  if (optimistic === 'unknown') {
    return { icon: 'unknown', stageKey: 'timeout', tone: 'wait', actionable: true }
  }
  if (optimistic === 'failed') {
    return { icon: 'failed', stageKey: 'failed', tone: 'danger', actionable: true }
  }
  if (optimistic === 'confirmed' && !d) {
    return { icon: 'clock', stageKey: 'saved', tone: 'wait', actionable: false }
  }
  if (!d) {
    return web
      ? { icon: 'double_check', stageKey: 'replied', tone: 'muted', actionable: false }
      : { icon: 'terminal', stageKey: 'replied', tone: 'muted', actionable: false }
  }
  if (d.status === 'closed' || d.stage === 'cancelled') {
    return { icon: 'cancelled', stageKey: 'cancelled', tone: 'muted', actionable: false }
  }
  if (d.stage === 'failed') {
    return { icon: 'failed', stageKey: 'failed', tone: 'danger', actionable: true }
  }
  if (d.stage === 'timeout') {
    return { icon: 'unknown', stageKey: 'timeout', tone: 'wait', actionable: true }
  }
  if (d.stage === 'expired') {
    return { icon: 'expired', stageKey: 'expired', tone: 'wait', actionable: true }
  }
  if (d.status === 'woke' || d.stage === 'processing') {
    return { icon: 'double_check', stageKey: 'processing', tone: 'run', actionable: false }
  }
  if (d.status === 'delivered') {
    // 未匹配到新轮次的独立已送达（stage === 'claimed'）只给单勾，匹配到轮次并完成给双勾
    if (d.stage === 'claimed' || d.stage === 'dispatched') {
      return { icon: 'check', stageKey: d.stage, tone: 'muted', actionable: false }
    }
    return { icon: 'double_check', stageKey: 'replied', tone: 'muted', actionable: false }
  }
  if (d.stage === 'dispatched' || d.stage === 'claimed') {
    return {
      icon: 'check',
      stageKey: d.stage,
      tone: d.status === 'offline' ? 'wait' : 'muted',
      actionable: false,
    }
  }
  return {
    icon: 'clock',
    stageKey: 'saved',
    tone: 'wait',
    actionable: !!d.command,
  }
}

// isDeviceOfflineCap：统一判断当前会话是否处于「设备离线/失联」态（而非会话主动下线或停下）。
export function isDeviceOfflineCap(
  s: Pick<Session, 'delivery_cap' | 'state' | 'offline_at' | 'stopped_at' | 'retired_at'>,
): boolean {
  if (s.state === 'ended' || s.retired_at || s.offline_at || s.stopped_at) return false
  return s.state === 'lost' || s.delivery_cap?.mode === 'offline_queue'
}

// composerShowsCapNotice：常态立即送达、运行中排队、未待命待送与压缩中（顶栏已有横幅）一律不在输入区上方常驻提示条，
// 消除每个会话上方冗余的「留到终端下一轮」文案；仅在异常阻塞态（只读、设备离线或会话下线/停下待接任）展示简明说明。
export function composerShowsCapNotice(cap?: DeliveryCap | null): boolean {
  if (!cap) return false
  if (!cap.can_send) return true
  return cap.mode === 'offline_queue'
}

export type ComposerSendActionKind = 'send' | 'queue' | 'save'

// resolveComposerSendAction：按 delivery_cap 决定发送按钮的无障碍名称与提示，替代输入框上方常驻提示条。
export function resolveComposerSendAction(cap?: DeliveryCap | null): ComposerSendActionKind {
  if (!cap) return 'send'
  if (cap.mode === 'busy_queue') return 'queue'
  if (cap.mode === 'next_turn_only' || cap.mode === 'offline_queue' || cap.mode === 'compact_paused') return 'save'
  return 'send'
}

// formatRealTurnDuration：仅在真实起止时间有效且 >= 1 秒时输出英文单位短格式（如 38s、12m、1h 5m），
// 不加中文前缀，未知或无效时返回空串隐藏（R-905 §10，仅用于会话过程条，不改其他界面时间格式）。
export function formatRealTurnDuration(start?: string | null, end?: string | null): string {
  if (!start || !end) return ''
  const ms = Date.parse(end) - Date.parse(start)
  if (!Number.isFinite(ms) || ms < 1000) return ''
  const sec = Math.round(ms / 1000)
  if (sec < 60) return `${sec}s`
  const min = Math.floor(sec / 60)
  const remSec = sec % 60
  if (min < 60) {
    return remSec > 0 && min < 5 ? `${min}m ${remSec}s` : `${min}m`
  }
  const hr = Math.floor(min / 60)
  const remMin = min % 60
  return remMin > 0 ? `${hr}h ${remMin}m` : `${hr}h`
}

// ---------- 第三轮视觉减法纯逻辑（R-905 §11.2）：连续用户消息分组 ----------

export const CONSECUTIVE_GROUP_MS = 5 * 60 * 1000

export type UserGroupPos = 'single' | 'first' | 'middle' | 'last'

export type UserGroupMeta = {
  pos: UserGroupPos
  showMeta: boolean
  tightTop: boolean
}

export type ConsecutiveUserEntry = {
  key: string
  source: 'web' | 'terminal'
  at: string
  delivery?: WebDelivery | null
  hasFiles?: boolean
  mutable?: boolean
  optimisticState?: OptimisticSend['state']
}

export type UserGroupSegment =
  | { kind: 'user'; entry: ConsecutiveUserEntry }
  | { kind: 'break' }

// isUserMessageMergeable：待送、失败、未知、取消、超时、可变更排队与带附件的消息绝不合并（R-905 §11.2）。
export function isUserMessageMergeable(entry: ConsecutiveUserEntry): boolean {
  if (entry.hasFiles) return false
  if (entry.mutable) return false
  if (entry.optimisticState) return false
  const ms = Date.parse(entry.at)
  if (!Number.isFinite(ms)) return false
  const d = entry.delivery
  if (d) {
    if (d.mutable || d.command) return false
    if (d.status === 'queued' || d.status === 'offline' || d.status === 'closed') return false
    const vis = resolveDeliveryVisual(d, undefined, entry.source === 'web')
    if (vis.actionable) return false
    if (
      vis.icon === 'spinner' ||
      vis.icon === 'clock' ||
      vis.icon === 'unknown' ||
      vis.icon === 'failed' ||
      vis.icon === 'expired' ||
      vis.icon === 'cancelled'
    ) {
      return false
    }
  }
  return true
}

// computeUserGroupMap：同一来源、同一发送者、默认 5 分钟内无其他内容穿插的连续普通消息按组收紧，只在末尾显示普通时间。
export function computeUserGroupMap(
  segments: readonly UserGroupSegment[],
  windowMs: number = CONSECUTIVE_GROUP_MS,
): Map<string, UserGroupMeta> {
  const out = new Map<string, UserGroupMeta>()
  let run: { key: string; source: 'web' | 'terminal'; ms: number }[] = []

  const flush = () => {
    if (!run.length) return
    if (run.length === 1) {
      out.set(run[0].key, { pos: 'single', showMeta: true, tightTop: false })
    } else {
      run.forEach((item, idx) => {
        const pos: UserGroupPos = idx === 0 ? 'first' : idx === run.length - 1 ? 'last' : 'middle'
        out.set(item.key, {
          pos,
          showMeta: idx === run.length - 1,
          tightTop: idx > 0,
        })
      })
    }
    run = []
  }

  for (const seg of segments) {
    if (seg.kind === 'break') {
      flush()
      continue
    }
    const { entry } = seg
    if (!isUserMessageMergeable(entry)) {
      flush()
      out.set(entry.key, { pos: 'single', showMeta: true, tightTop: false })
      continue
    }
    const ms = Date.parse(entry.at)
    const prev = run[run.length - 1]
    if (prev && prev.source === entry.source && Math.abs(ms - prev.ms) <= windowMs) {
      run.push({ key: entry.key, source: entry.source, ms })
    } else {
      flush()
      run.push({ key: entry.key, source: entry.source, ms })
    }
  }
  flush()
  return out
}
