// 会话卡片底部的「待处理」条（R-480，D-6628 做法一）：状态标只写会话自己的状态，
// 归这个会话的「待处理」事项单独放在卡片底部一条——共几项、按类型分几项、涉及哪些编号。
export type PendItem = { kind: string; code?: string }

export type PendSummary = { n: number; kinds: { kind: string; n: number }[]; codes: string[] }

// pendSummary：类型按首次出现的先后（条目已按急缓排好），编号去重。
export function pendSummary(items: PendItem[]): PendSummary {
  const kinds: { kind: string; n: number }[] = []
  const codes: string[] = []
  for (const a of items) {
    const k = kinds.find((x) => x.kind === a.kind)
    if (k) k.n++
    else kinds.push({ kind: a.kind, n: 1 })
    if (a.code && !codes.includes(a.code)) codes.push(a.code)
  }
  return { n: items.length, kinds, codes }
}
