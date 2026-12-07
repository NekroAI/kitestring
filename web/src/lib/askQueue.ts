// 审批抽屉前后切换的队列（R-510、R-668）：只走当前范围里计入「待处理」件数的条目，「第 n / m 项」的 m 与标题「待处理 n」一致。
// 只告知、不计件数的条目（已被主调度 / 主助理放行的会话草稿）照样能打开，只是不排进队列。
// 全局系统级受阻告警（project_id 为空）在任何范围下都在队列里。
export type QItem = { key: string; kind: string; projectId: string; counted: boolean }

export function askQueue<T extends QItem>(asks: T[], inScope: (projectId: string) => boolean): T[] {
  return asks.filter((a) => a.counted && ((a.kind === 'alert' && !a.projectId) || inScope(a.projectId)))
}
