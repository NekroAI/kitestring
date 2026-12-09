import { assetName, type AssetLite, type AssetRefLite, type VersionLite } from './assets.ts'

// 印记编号解析与素材索引纯函数（R-699）：抽离自 ui/refmark.tsx，便于直接单测。

export type RefKind = 'req' | 'plan' | 'dec' | 'secret' | 'asset'

export type RefInfo = {
  kind: RefKind
  id?: string // 凭据的内部 ID（凭据页按它打开详情）
  code: string
  title: string
  status: string
  turn: boolean // 轮到你处理
  reqCode?: string // 决策挂在哪条需求上
  planCode?: string
  stage?: number
  project?: string
  projectId?: string // 素材所属项目 ID（跳转资源库定位）
  doc?: boolean // 素材是文档（R-621，印记画成书页）
}

// 编号前后不能紧挨字母、数字或连字符（“R-95-D”这类子编号不识别）。
// R-699：纳入 A-\d+ 素材编号，与 R/P/D/S 一致作为全站一等引用。
export const refPattern = /(?<![A-Za-z0-9_-])([RPDSA]-\d+)(?![A-Za-z0-9_-])/g
// 讨论正文（R-621）只认需求、计划、素材：和纸鸢拒绝范围外引用时认的一致（后端 refCodes）
export const discussRefPattern = /(?<![A-Za-z0-9_-])([RPA]-\d+)(?![A-Za-z0-9_-])/g

export const refKind = (code: string): RefKind | null =>
  code.startsWith('R-') ? 'req' : code.startsWith('P-') ? 'plan' : code.startsWith('D-') ? 'dec' : code.startsWith('S-') ? 'secret' : code.startsWith('A-') ? 'asset' : null

// shortTitle：引用里用的短标题：有「：」时取前半句，否则截到 12 个字。
export function shortTitle(title: string): string {
  const head = title.split(/[：:]/)[0].trim()
  const s = head.length >= 2 && head.length <= 14 ? head : title
  return s.length > 12 ? s.slice(0, 12) + '…' : s
}

function metaTitleOf(meta: unknown): string {
  if (!meta || typeof meta !== 'object') return ''
  const m = meta as Record<string, unknown>
  if (typeof m.title === 'string' && m.title.trim()) return m.title.trim()
  if (m.display && typeof m.display === 'object') {
    const d = m.display as Record<string, unknown>
    if (typeof d.name === 'string' && d.name.trim()) return d.name.trim()
  }
  return ''
}

export type AssetIndexInput = Pick<AssetLite, 'code' | 'uid' | 'key' | 'kind' | 'status' | 'project_id'> & {
  variant?: string
  parent?: AssetRefLite | null
  latest?: (Pick<VersionLite, 'name'> & { meta?: unknown }) | null
}

// assetRefTitle：素材在印记芯片上的标题——优先 display.name（latest.name），其次 meta.title / meta.display.name，再退回 assetName（去命名空间前缀的短名或 key）。
export function assetRefTitle(a: AssetIndexInput): string {
  const n = (a.latest?.name ?? '').trim() || metaTitleOf(a.latest?.meta)
  if (n) return a.parent && a.variant ? `${n} · ${a.variant}` : n
  return assetName(a)
}

export function assetToRefInfo(a: AssetIndexInput, projectName?: string): RefInfo {
  return {
    kind: 'asset',
    code: a.code,
    title: assetRefTitle(a),
    status: a.status,
    turn: false,
    project: projectName || undefined,
    projectId: a.project_id || undefined,
    doc: a.kind === 'doc',
  }
}

// activateRefEvent：点击或键盘触发 RefChip 时，阻止冒泡与默认行为（防止嵌入 radio / checkbox / button / label 选项内误选该选项）。
export function activateRefEvent(e: { stopPropagation: () => void; preventDefault: () => void }, open: (code: string) => void, code: string) {
  e.stopPropagation()
  e.preventDefault()
  open(code)
}
