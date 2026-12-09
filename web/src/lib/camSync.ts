// 3D 变体并排对比的相机同步（R-701）：记录相对模型中心与初始取景距离归一化的相机姿态，
// 拖动 / 缩放任意一个 3D 视口时，其余兄弟视口同步跟随旋转与缩放。
// 保持纯数据、不依赖 three.js，避免把 three.js 拉进首屏包。

export type CamPose = {
  // 单位化的观察方向（从 target 指向 camera）
  dir: [number, number, number]
  // 相对该视口初始取景距离的比例（1 = 初始距离）
  zoom: number
  // target 相对初始取景距离的偏移
  pan: [number, number, number]
}

export type CamListener = (pose: CamPose, from: string) => void

export type CamSync = {
  publish: (from: string, pose: CamPose) => void
  subscribe: (fn: CamListener) => () => void
  latest: () => CamPose | null
}

export function createCamSync(): CamSync {
  let cur: CamPose | null = null
  const subs = new Set<CamListener>()
  return {
    publish(from, pose) {
      cur = pose
      for (const fn of subs) fn(pose, from)
    },
    subscribe(fn) {
      subs.add(fn)
      return () => {
        subs.delete(fn)
      }
    },
    latest: () => cur,
  }
}
