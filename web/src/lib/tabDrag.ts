// 手机底部导航胶囊的拖动（R-531）：按住横拖，选中滑块跟着手指走，松手吸附到最近一格并切到那一页；轻点照常。
// 手感照搬 nekro-nxt apps/web/src/app/shell/rail-steering.ts（同为 AGPL-3.0，NekroAI）：横移 8px 起算拖动、竖移 10px 算放弃，
// 手指离开胶囊 36px 以外放弃；滑块从它当前的位置被「捡起来」，和手指的差距在随后几次移动里收拢，不会一下跳到手指下。
// 这里只放纯函数，DOM 接线在 app/tabDrag.ts。

export const DRAG_SLOP = 8
export const CANCEL_SLOP = 10
export const LEAVE_DISTANCE = 36

// intent：按下之后这一段位移算什么。拖动开始后不再回头判断
export function intent(dx: number, dy: number): 'wait' | 'drag' | 'cancel' {
  if (Math.abs(dy) >= CANCEL_SLOP && Math.abs(dy) > Math.abs(dx)) return 'cancel'
  if (Math.abs(dx) >= DRAG_SLOP) return 'drag'
  return 'wait'
}

// slide：滑块左边相对第一格的位移（px）。origin 是按下的那一格，catchUp 是捡起时滑块离那一格还差多少（动画中途被按住）
export function slide(origin: number, dx: number, cell: number, count: number, catchUp = 0): number {
  const x = origin * cell + dx + catchUp
  return Math.min((count - 1) * cell, Math.max(0, x))
}

// nearest：滑块在 x 时离哪一格最近（按格子中线算）
export function nearest(x: number, cell: number, count: number): number {
  if (cell <= 0) return 0
  return Math.min(count - 1, Math.max(0, Math.round(x / cell)))
}

// shrink：每次移动把捡起时的差距收掉 40%，不到半像素就归零
export const shrink = (catchUp: number) => (Math.abs(catchUp) < 0.5 ? 0 : catchUp * 0.6)

// outside：手指是不是离开胶囊太远（放弃这次拖动，滑块回原处）
export function outside(x: number, y: number, r: { left: number; right: number; top: number; bottom: number }, d = LEAVE_DISTANCE): boolean {
  return y < r.top - d || y > r.bottom + d || x < r.left - d || x > r.right + d
}
