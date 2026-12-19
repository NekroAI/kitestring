import type { Schemas } from '../api/client.ts'

// 工具调用忠实呈现工具（#10 / #14 / 评审 §3.3）：
// 严格遵循后端 internal/hub/turns.go 的 ToolCall 契约（仅含 name / brief / at / sub，上限 200 条）：
// - 绝不伪造单条完成勾、错误态、耗时或生成式摘要；
// - 识别常见工具动作名、语义分类与路径尾部文件名，未知工具保留原名；
// - 超过记录上限（tools.n > tools.list.length）时如实提示轮级总数与已记录条数，不假称第 200 条是最后一步。

export type ToolCall = Schemas['ToolCall']

export type ToolCategory =
  | 'read'
  | 'edit'
  | 'write'
  | 'shell'
  | 'search'
  | 'plan'
  | 'agent'
  | 'web'
  | 'ask'
  | 'media'
  | 'mcp'
  | 'other'

type ToolMeta = { verb: string; category: ToolCategory }

const EXACT_TOOL_META: Record<string, ToolMeta> = {
  read: { verb: '读取', category: 'read' },
  read_file: { verb: '读取', category: 'read' },
  view_file: { verb: '查看', category: 'read' },
  view_file_outline: { verb: '查看结构', category: 'read' },
  view_code_item: { verb: '查看定义', category: 'read' },
  cat: { verb: '读取', category: 'read' },
  edit: { verb: '修改', category: 'edit' },
  multiedit: { verb: '修改', category: 'edit' },
  edit_file: { verb: '修改', category: 'edit' },
  replace_file_content: { verb: '修改', category: 'edit' },
  multi_replace_file_content: { verb: '修改', category: 'edit' },
  apply_patch: { verb: '修改', category: 'edit' },
  notebookedit: { verb: '编辑笔记', category: 'edit' },
  write: { verb: '写入', category: 'write' },
  write_file: { verb: '写入', category: 'write' },
  write_to_file: { verb: '写入', category: 'write' },
  bash: { verb: '执行命令', category: 'shell' },
  exec: { verb: '执行命令', category: 'shell' },
  exec_command: { verb: '执行命令', category: 'shell' },
  local_shell: { verb: '执行命令', category: 'shell' },
  shell: { verb: '执行命令', category: 'shell' },
  pwsh: { verb: '执行命令', category: 'shell' },
  run_command: { verb: '执行命令', category: 'shell' },
  manage_task: { verb: '管理任务', category: 'shell' },
  schedule: { verb: '设置定时', category: 'shell' },
  grep: { verb: '检索', category: 'search' },
  grep_search: { verb: '检索', category: 'search' },
  ripgrep: { verb: '检索', category: 'search' },
  search: { verb: '检索', category: 'search' },
  glob: { verb: '查找文件', category: 'search' },
  find: { verb: '查找文件', category: 'search' },
  find_by_name: { verb: '查找文件', category: 'search' },
  list_dir: { verb: '浏览目录', category: 'search' },
  ls: { verb: '浏览目录', category: 'search' },
  webfetch: { verb: '读取网页', category: 'web' },
  fetch_url: { verb: '读取网页', category: 'web' },
  read_url_content: { verb: '读取网页', category: 'web' },
  websearch: { verb: '搜索网页', category: 'web' },
  search_web: { verb: '搜索网页', category: 'web' },
  agent: { verb: '委派子任务', category: 'agent' },
  task: { verb: '委派子任务', category: 'agent' },
  invoke_subagent: { verb: '委派子任务', category: 'agent' },
  define_subagent: { verb: '定义子任务', category: 'agent' },
  manage_subagents: { verb: '管理子任务', category: 'agent' },
  send_message: { verb: '协同消息', category: 'agent' },
  run_workflow: { verb: '运行工作流', category: 'agent' },
  swarm: { verb: '协同子任务', category: 'agent' },
  todowrite: { verb: '更新任务清单', category: 'plan' },
  update_steps: { verb: '更新任务清单', category: 'plan' },
  exit_plan_mode: { verb: '提交方案', category: 'plan' },
  enter_plan_mode: { verb: '进入规划', category: 'plan' },
  ask_question: { verb: '向你确认', category: 'ask' },
  askuserquestion: { verb: '向你确认', category: 'ask' },
  generate_image: { verb: '生成图片', category: 'media' },
  skill: { verb: '调用技能', category: 'mcp' },
  call_mcp_tool: { verb: '调用扩展', category: 'mcp' },
  list_resources: { verb: '列出资源', category: 'mcp' },
  read_resource: { verb: '读取资源', category: 'mcp' },
}

const CATEGORY_SUMMARY_LABEL: Record<ToolCategory, string> = {
  read: '查看',
  edit: '修改',
  write: '写入',
  shell: '命令',
  search: '检索',
  plan: '清单',
  agent: '子任务',
  web: '网页',
  ask: '提问',
  media: '生成',
  mcp: '扩展',
  other: '其他',
}

export function resolveToolVerb(toolName: string): {
  verb: string
  technical: string
  recognized: boolean
  category: ToolCategory
} {
  const raw = (toolName || '').trim()
  if (!raw) return { verb: '工具步骤', technical: '', recognized: false, category: 'other' }
  const cleaned = raw.replace(/^(?:default_api:|mcp__|mcp_kitestring_|mcp:kitestring:|kitestring\/)/i, '')
  const lower = cleaned.toLowerCase()
  const mapped = EXACT_TOOL_META[lower]
  if (mapped) return { verb: mapped.verb, technical: raw, recognized: true, category: mapped.category }
  if (raw.includes('__') || raw.includes('/') || raw.startsWith('mcp:')) {
    return { verb: cleaned, technical: raw, recognized: false, category: 'mcp' }
  }
  return { verb: cleaned, technical: raw, recognized: false, category: 'other' }
}

export type PathSplit = {
  dir: string
  base: string
  full: string
}

// extractPathTail：识别路径类 brief，拆分目录前缀与尾部文件名（含可选 :行号），
// 保证 320px 窄屏优先展示关键文件名而非只剩 `web/src/ap…`（#10）。
export function extractPathTail(brief?: string | null): PathSplit | null {
  const s = (brief ?? '').trim()
  if (!s || s.includes('\n')) return null
  const unwrapped =
    (s.startsWith('"') && s.endsWith('"')) || (s.startsWith("'") && s.endsWith("'"))
      ? s.slice(1, -1).trim()
      : s
  if (!unwrapped || /\s/.test(unwrapped)) return null
  if (/^https?:\/\//i.test(unwrapped)) return null
  const normalized = unwrapped.replace(/\\/g, '/')
  const trimmed = normalized.replace(/\/+$/, '')
  const idx = trimmed.lastIndexOf('/')
  if (idx <= 0 || idx >= trimmed.length - 1) return null
  return {
    dir: trimmed.slice(0, idx + 1),
    base: trimmed.slice(idx + 1),
    full: s,
  }
}

export type ToolRowPresentation = {
  verb: string
  technical: string
  recognized: boolean
  category: ToolCategory
  /** 优先显示的简短对象（文件路径优先尾部文件名；命令保留首行原文；无 brief 为空）。 */
  primaryObject: string
  /** 路径目录前缀（宽屏或详情展开可见）。 */
  dirPrefix: string
  /** 完整原始 brief（点击行展开或悬停可见）。 */
  fullBrief: string
  isPath: boolean
  sub: boolean
}

export function presentToolCall(call: ToolCall): ToolRowPresentation {
  const { verb, technical, recognized, category } = resolveToolVerb(call.name)
  const fullBrief = (call.brief ?? '').trim()
  const path = extractPathTail(fullBrief)
  if (path) {
    return {
      verb,
      technical,
      recognized,
      category,
      primaryObject: path.base,
      dirPrefix: path.dir,
      fullBrief,
      isPath: true,
      sub: !!call.sub,
    }
  }
  const firstLine = fullBrief ? (fullBrief.split('\n')[0] ?? '').trim() : ''
  return {
    verb,
    technical,
    recognized,
    category,
    primaryObject: firstLine,
    dirPrefix: '',
    fullBrief,
    isPath: false,
    sub: !!call.sub,
  }
}

export type LiveToolPresentation = {
  verb: string
  primaryObject: string
  fullBrief: string
  category: ToolCategory
  /** 语义化的单行实时动态描述，例如「写入 CommandPaletteModal.tsx」「执行命令 grep -rnE …」 */
  text: string
  isPath: boolean
}

// parseLiveToolText：把后端上报的 `last_tool`（如 `write_file · CommandPaletteModal.tsx`）转为语义中文与真实分类图标，
// 消除底部实时条与侧栏工作态里的裸英文工具名与千篇一律的「最近调用」。
export function parseLiveToolText(raw?: string | null): LiveToolPresentation | null {
  const s = (raw ?? '').trim()
  if (!s) return null
  const sepIdx = s.indexOf(' · ')
  const name = sepIdx >= 0 ? s.slice(0, sepIdx).trim() : s
  const brief = sepIdx >= 0 ? s.slice(sepIdx + 3).trim() : ''
  const p = presentToolCall({ name, brief, at: '', sub: false })
  const shortObj =
    p.primaryObject.length > 42 ? `${p.primaryObject.slice(0, 41)}…` : p.primaryObject
  const text = shortObj ? `${p.verb} ${shortObj}` : p.verb
  return {
    verb: p.verb,
    primaryObject: shortObj,
    fullBrief: p.fullBrief,
    category: p.category,
    text,
    isPath: p.isPath,
  }
}

export type ToolCapsuleSummary = {
  /** 折叠态主标题，例如「读取 ConversationPane.tsx」「执行命令 pnpm test」「本轮共 237 步」。 */
  headline: string
  /** 补充计数或截断披露，例如「共 4 步」「已记录 200 条明细」。 */
  meta: string
  /** 若有内部动态，单独标出，绝不把内部来信伪装成工具输出。 */
  internalLabel: string
  /** 代表工具的语义类别，用于渲染真实图标（文件/终端/检索/清单/子任务等）。 */
  category: ToolCategory
  /** 基于真实已记录步骤的分类汇总（供悬停提示，零编造）。 */
  breakdown: string
}

function buildCategoryBreakdown(tools: readonly ToolCall[]): string {
  if (tools.length <= 1) return ''
  const counts = new Map<ToolCategory, number>()
  for (const call of tools) {
    const { category } = resolveToolVerb(call.name)
    counts.set(category, (counts.get(category) ?? 0) + 1)
  }
  const parts = [...counts.entries()]
    .sort((a, b) => b[1] - a[1])
    .slice(0, 4)
    .map(([cat, n]) => `${CATEGORY_SUMMARY_LABEL[cat]} ${n}`)
  return parts.join(' · ')
}

export function formatToolCapsuleSummary(opts: {
  tools: readonly ToolCall[]
  toolCount: number
  internalTotal: number
  truncated: boolean
  isAfterTurn?: boolean
}): ToolCapsuleSummary {
  const { tools, toolCount, internalTotal, truncated, isAfterTurn } = opts
  const internalLabel = internalTotal > 0 ? `${internalTotal} 条内部动态` : ''
  const breakdown = buildCategoryBreakdown(tools)

  if (toolCount <= 0) {
    return {
      headline: internalLabel || '过程记录',
      meta: '',
      internalLabel: '',
      category: 'other',
      breakdown: '',
    }
  }

  // 截断态（>200 条或记录不全）：绝不把最后一条记录假称为最后一步，忠实披露轮级统计与已记录条数
  if (truncated) {
    const recorded = tools.length
    const prefix = isAfterTurn ? '轮间共' : '本轮共'
    return {
      headline: `${prefix} ${toolCount} 步`,
      meta: recorded > 0 ? `已记录 ${recorded} 条明细` : '',
      internalLabel,
      category: tools.length > 0 ? resolveToolVerb(tools[tools.length - 1].name).category : 'other',
      breakdown,
    }
  }

  const rep = tools[tools.length - 1]
  if (!rep) {
    return {
      headline: isAfterTurn ? `轮间 ${toolCount} 步` : `${toolCount} 步`,
      meta: '',
      internalLabel,
      category: 'other',
      breakdown: '',
    }
  }

  const p = presentToolCall(rep)
  const shortObj =
    p.primaryObject.length > 36 ? `${p.primaryObject.slice(0, 35)}…` : p.primaryObject
  const baseAction = shortObj ? `${p.verb} ${shortObj}` : p.verb
  const headline = isAfterTurn ? `子任务 · ${baseAction}` : baseAction
  const meta = toolCount > 1 ? `共 ${toolCount} 步` : ''
  return { headline, meta, internalLabel, category: p.category, breakdown }
}
