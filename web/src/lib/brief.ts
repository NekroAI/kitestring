import type { Arrangement, MorningReport, Project } from '../api/client.ts'
import type { PendingPhase } from './arrange.ts'

export const BRIEF_TTL = 12 * 3600e3

// headlineOf：一句话结论；老数据没有时取第一句，整句交给界面按可用宽度省略；只为防止异常长的句子，兜底截到 160 字。
export function headlineOf(headline: string | undefined, text: string | undefined): string {
  const h = (headline ?? '').trim()
  if (h) return h
  const first = ((text ?? '').trim().split(/(?<=[。！？!?；;\n])/)[0] ?? '').trim()
  const chars = [...first]
  return chars.length > 160 ? chars.slice(0, 160).join('') + '…' : first
}

export type BriefItem = {
  id: string
  role: 'aide' | 'pm'
  bySession?: string
  projectId: string
  projectName: string
  head: string
  look: string[]
  text: string
  at: string
  report?: boolean
}

export type TickerItem =
  | { id: string; kind: 'report'; projectName: string; brief: BriefItem }
  | { id: string; kind: 'arrange'; projectName: string; arrange: Arrangement }
  | { id: string; kind: 'brief'; projectName: string; brief: BriefItem }

export type BriefProjectInput = Pick<
  Project,
  'id' | 'name' | 'brief' | 'brief_by' | 'brief_at' | 'brief_headline' | 'brief_look' | 'hidden'
>

export type TopTickerInput = {
  arrangements: Arrangement[]
  pending: ReadonlyMap<string, PendingPhase>
  projects: BriefProjectInput[]
  reports: MorningReport[]
  now: number
  awayReport?: { id: string; head: string; at: string } | null
  briefTTL?: number
}

// buildTopTicker：整合顶部滚动条数据（R-490，D-6984 方案 A）——
// 顺序为：未读离开报告 → 生效中的当前安排 → 项目简报（按更新时间新到旧）。
// 撤销期已走完（phase !== 'wait'）的安排立刻离开滚动流与列表；超过 TTL 或已隐藏项目的简报不入条。
export function buildTopTicker({
  arrangements,
  pending,
  projects,
  reports,
  now,
  awayReport,
  briefTTL = BRIEF_TTL,
}: TopTickerInput): {
  arrangements: Arrangement[]
  briefs: BriefItem[]
  ticker: TickerItem[]
  multiProject: boolean
} {
  const activeArr = arrangements.filter((a) => {
    const e = pending.get(`arrange:${a.code}`)
    return !e || e.phase === 'wait'
  })

  const projectBriefs: BriefItem[] = []
  for (const p of projects) {
    if (!p.brief || !p.brief_at || p.hidden) continue
    const ts = Date.parse(p.brief_at)
    if (Number.isNaN(ts) || now - ts >= briefTTL) continue
    projectBriefs.push({
      id: `pm:${p.id}`,
      role: 'pm',
      bySession: p.brief_by || undefined,
      projectId: p.id,
      projectName: p.name,
      head: headlineOf(p.brief_headline, p.brief),
      look: p.brief_look ?? [],
      text: p.brief,
      at: p.brief_at,
    })
  }
  for (const r of reports) {
    if (!r.note) continue
    projectBriefs.push({
      id: `aide:${r.project_id}`,
      role: 'aide',
      bySession: r.note.by ?? r.grant?.session_key ?? undefined,
      projectId: r.project_id,
      projectName: r.project_name,
      head: headlineOf(r.note.headline, r.note.text),
      look: r.note.look ?? [],
      text: r.note.text,
      at: r.note.at,
    })
  }
  projectBriefs.sort((a, b) => b.at.localeCompare(a.at))

  const reportItem: BriefItem | null = awayReport
    ? {
        id: `away:${awayReport.id}`,
        role: 'aide',
        projectId: '',
        projectName: '',
        head: awayReport.head,
        look: [],
        text: '',
        at: awayReport.at,
        report: true,
      }
    : null

  const projectIds = new Set<string>()
  for (const a of activeArr) if (a.project_id) projectIds.add(a.project_id)
  for (const b of projectBriefs) if (b.projectId) projectIds.add(b.projectId)
  const multiProject = projectIds.size > 1

  const ticker: TickerItem[] = []
  if (reportItem) ticker.push({ id: reportItem.id, kind: 'report', projectName: '', brief: reportItem })
  for (const a of activeArr) ticker.push({ id: `arrange:${a.code}`, kind: 'arrange', projectName: a.project_name, arrange: a })
  for (const b of projectBriefs) ticker.push({ id: b.id, kind: 'brief', projectName: b.projectName, brief: b })

  const briefs = reportItem ? [reportItem, ...projectBriefs] : projectBriefs
  return { arrangements: activeArr, briefs, ticker, multiProject }
}
