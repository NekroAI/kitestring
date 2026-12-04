// 项目印的颜色（R-535）：色名存在服务端项目上（projects.color，空 = 自动），各设备、各标签页一致。
// 色板与后端 internal/store/projects.go 的 ProjectColors 一一对应。

export type ColorKey = 'cinnabar' | 'amber' | 'slate' | 'ink' | 'violet' | 'indigo' | 'purple' | 'jade' | 'teal'

// 渐变起止色。朱砂、藤黄、灰靛、暖墨、紫藤取自各项目自己的品牌主色；黛蓝、绀紫、石绿、青碧沿用原来的项目色
export const PALETTE: Record<ColorKey, readonly [string, string]> = {
  cinnabar: ['#d9503d', '#a9311f'],
  amber: ['#d49d36', '#a06c0c'],
  slate: ['#4a679d', '#2f4a7a'],
  ink: ['#57544e', '#1b1a17'],
  violet: ['#a88bfa', '#6c31e3'],
  indigo: ['#4f86c6', '#2f5d8c'],
  purple: ['#8a6fd0', '#5a3f9e'],
  jade: ['#47a37d', '#2f7a5b'],
  teal: ['#3f9db1', '#1f6a80'],
}

// 右键菜单里的顺序
export const COLOR_KEYS = Object.keys(PALETTE) as ColorKey[]

// 自动取色池：不含朱砂（留给纸鸢自己），也不含只为个别项目准备的暖墨、紫藤、灰靛
export const AUTO_POOL: readonly ColorKey[] = ['indigo', 'purple', 'jade', 'amber', 'teal']

export const isColorKey = (c: string | undefined | null): c is ColorKey => !!c && Object.hasOwn(PALETTE, c)

// autoColor：按项目 ID 取色，同一个项目各处颜色一致
export function autoColor(id: string): ColorKey {
  let h = 0
  for (let i = 0; i < id.length; i++) h = (h * 31 + id.charCodeAt(i)) >>> 0
  return AUTO_POOL[h % AUTO_POOL.length]
}

type Colored = { id: string; color?: string | null }

// colorOf：项目设了颜色用它，没设（或色名不认识）按 ID 自动取色
export function colorOf(p: Colored | undefined, id = p?.id ?? ''): ColorKey {
  return isColorKey(p?.color) ? p.color : autoColor(id)
}

// spaceCells：工作空间印框的分段颜色——按工作空间里的成员顺序取前 4 个项目的颜色；已删除的成员跳过
export function spaceCells(memberIds: readonly string[], projects: readonly Colored[]): ColorKey[] {
  const byId = new Map(projects.map((p) => [p.id, p]))
  const out: ColorKey[] = []
  for (const id of memberIds) {
    const p = byId.get(id)
    if (!p) continue
    out.push(colorOf(p))
    if (out.length === 4) break
  }
  return out
}

// frameRing：工作空间朱文框印（R-535，D-8483）的印框背景，按成员颜色分段，段间留小缺口像印章崩口。
// 起点转 -45°，4 段时四条边各一段、缺口落在四角；2 段是右上一段、左下一段；3 段从 -60° 起均分。
// 框段用各色的浅端；深色主题下暖墨、灰靛太暗，由 index.css 的 --seal-line-<色> 调亮。1 个成员整圈一色，空工作空间一圈淡灰。
export const FRAME_GAP = 7
export function frameRing(cells: readonly ColorKey[]): string {
  const n = cells.length
  if (n === 0) return 'var(--seal-line-empty)'
  const line = (c: ColorKey) => `var(--seal-line-${c}, ${PALETTE[c][0]})`
  if (n === 1) return line(cells[0])
  const seg = 360 / n
  const g = FRAME_GAP / 2
  const stops = cells.map((c, i) => `${line(c)} ${i * seg + g}deg ${(i + 1) * seg - g}deg, transparent ${(i + 1) * seg - g}deg ${(i + 1) * seg + g}deg`)
  return `conic-gradient(from ${n === 3 ? -60 : -45}deg, transparent 0deg ${g}deg, ${stops.join(', ')})`
}
