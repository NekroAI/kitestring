// 历史决策编号窗口判定（R-432）：/api/decisions 列表最多返回最近 500 条；
// 满 500 条时，序号小于当前窗口下限的历史 D-x 仍视为可点击的决策印记，点开后经单条接口按需拉取。
export const DEC_INDEX_LIMIT = 500

export type DecWindow = { truncated: boolean; minSeq: number }

export function parseDecSeq(code: string): number {
  if (!code.startsWith('D-')) return 0
  const n = Number(code.slice(2))
  return Number.isInteger(n) && n > 0 ? n : 0
}

export function buildDecWindow(codes: readonly string[]): DecWindow {
  let minSeq = Infinity
  for (const code of codes) {
    const seq = parseDecSeq(code)
    if (seq > 0 && seq < minSeq) minSeq = seq
  }
  const truncated = codes.length >= DEC_INDEX_LIMIT && Number.isFinite(minSeq)
  return { truncated, minSeq: Number.isFinite(minSeq) ? minSeq : 0 }
}

export function isHistoricalDecRef(code: string, win: DecWindow | null): boolean {
  if (!win?.truncated) return false
  const seq = parseDecSeq(code)
  return seq > 0 && seq < win.minSeq
}
