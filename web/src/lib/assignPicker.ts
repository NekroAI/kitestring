// 右键菜单里指派跨项目时，确认框的「重选会话」要回到会话列表（R-539）。
// 右键菜单点完就关、没有可重新打开的触发器，所以把「要重选的需求」放进一个小仓库，由 AssignPickerHost 画出会话列表。
export type PickerTarget = { code: string; projectId: string | null | undefined }

let current: PickerTarget | null = null
const subs = new Set<() => void>()
const emit = () => subs.forEach((f) => f())

export const openAssignPicker = (code: string, projectId: string | null | undefined) => {
  current = { code, projectId }
  emit()
}
export const closeAssignPicker = () => {
  if (!current) return
  current = null
  emit()
}
export const assignPickerTarget = () => current
export const subscribeAssignPicker = (f: () => void) => {
  subs.add(f)
  return () => void subs.delete(f)
}
