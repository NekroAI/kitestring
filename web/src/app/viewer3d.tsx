import { useEffect, useRef, useState } from 'react'
import { AmbientLight, AnimationMixer, AxesHelper, Bone, Euler, Group, Matrix4, Quaternion, TOUCH, Box3, DirectionalLight, HemisphereLight, Mesh, PerspectiveCamera, Scene, SkeletonHelper, SkinnedMesh, SRGBColorSpace, Vector3, WebGLRenderer, type AnimationAction, type AnimationClip, type Material, type Object3D } from 'three'
import { accel } from '../lib/accel'
import { GLTFLoader, type GLTF } from 'three/addons/loaders/GLTFLoader.js'
import { OrbitControls } from 'three/addons/controls/OrbitControls.js'
import { Loader2 } from 'lucide-react'
import { t } from '../i18n'
import { glbLoop, inferFps, wrapTime, type AnimSync, type ClipInfo } from '../lib/anim'
import type { CamSync } from '../lib/camSync'
import { isDoubleTap, KIND_GAP, swipeAsDrag, tapOf, wheel3d, WheelKind, type Tap } from '../lib/wheelKind'
import { scrollerOf } from '../ui/gesture'
import { cx } from '../lib/util'
import { fileUrl } from '../ui/attach'
import { attachShown, composeNotes, refPosition, targetOf, type Box, type ComposeItem, type ComposeNote, type NodeInfo } from '../lib/compose'
import { attachPhase, eventNotes, flashes, type ClipEvents, type EventNote } from '../lib/events'

// 资源库的 3D 查看（R-351 第 3 步）：只在抽屉切到「3D」时按需加载（app/assets.tsx 里 lazy import），three.js 不进首屏包。
// 顶点色：glTF 规定 COLOR_0 是线性值，GLTFLoader 原样读入、材质开 vertexColors，渲染输出转 sRGB；这里不再做任何颜色空间换算，
// 否则低多边形零件靠顶点色区分的橄榄绿、枪灰会整体发白或发暗。
// 手势见下面「手势」一节（R-378）；容器标 data-no-drag，手机底部抽屉不会把拖动当成下拉关闭。
//
// 动作动画（R-392）：传了 sync（lib/anim.ts 的同步时钟）时，加载后把 GLB 里的动作报给它，每帧按它算出的时间取姿势；
// 播放控件（app/animBar.tsx）和别的并排查看器共用同一个时钟，所以版本对比、候选并排时两边播的是同一动作的同一时刻。
// 本文件分三块：场景与取景、手势（setupControls，R-378 在这里接触控板 / 触屏手势）、动画（Anim）。动画不碰手势。

type Props = {
  url: string
  className?: string
  sync?: AnimSync // 共用的动画时钟；不传时只显示静止模型
  camSync?: CamSync // R-701：并排 3D 对比时同步相机视角与缩放
  label?: string // 并排时角上标的名字（如 v2）
  main?: boolean // 并排时正在看的那一版：动作列表、时长、截图顺序以它为准
  compose?: ComposeItem[] // R-407：这一版的挂件和比例参照（Hub 解析好的）；自动缩略图不走这里，不带挂件
  events?: ClipEvents // R-408：这一版的动作事件（挂上 / 摘下挂件、特效标记；音效由播放控件放，只有正在看的那一版出声）
  topRightInset?: boolean // R-698：右上角有全屏按钮时，提示条向下错位避免叠字
}

// ---------- 手势 ----------
// R-378：
// - 鼠标：拖动旋转、滚轮缩放，和原来一样（滚轮仍交给 OrbitControls 的缩放算法）。
// - 触控板：捏合（ctrl+wheel；Safari 是 gesturechange）缩放；双指滑动转模型。嵌在能滚动的抽屉 / 页面里时，
//   点一下模型才接管双指滑动（外框高亮），点外面或按 Esc 放开；没接管时双指滑动照常滚页面。审片舞台不滚动，直接接管。
// - 触屏：一指旋转、两指捏合缩放并平移（OrbitControls 的 touches，与 lib/wheelKind 的 touchOp 一致）、双击复位。
// 判别逻辑（滚轮 / 触控板 / 捏合、该转还是放行、双击）都在 lib/wheelKind.ts，单测覆盖。

// OrbitControls（three 0.170）的内部方法：借用它的旋转、缩放累加，阻尼和范围限制与拖动一致。升级 three 时核对这几个名字。
type OrbitInternals = {
  state: number
  _onMouseWheel: (e: WheelEvent) => void
  _rotateLeft: (angle: number) => void
  _rotateUp: (angle: number) => void
  _dollyIn: (scale: number) => void
  _handleMouseWheel: (e: { clientX: number; clientY: number; deltaY: number }) => void
  _customWheelEvent: (e: WheelEvent) => { clientX: number; clientY: number; deltaY: number }
}

// embeddedIn：模型所在的地方能不能上下滚动（抽屉、页面）。能滚就先不接管触控板双指滑动。
function embeddedIn(el: HTMLElement) {
  if (scrollerOf(el.parentElement)) return true
  const doc = document.scrollingElement
  return !!doc && doc.scrollHeight > window.innerHeight + 1 && getComputedStyle(document.body).overflowY !== 'hidden'
}

type Hooks = {
  engaged: (on: boolean) => void // 嵌入时被点开接管（画外框）
  passed: () => void // 没接管时一次双指滑动放给了页面（提示「点一下」）
  reset: () => void // 双击复位
}

function setupControls(cam: PerspectiveCamera, el: HTMLElement, hooks: Hooks) {
  const ctl = new OrbitControls(cam, el)
  ctl.enableDamping = true
  ctl.autoRotate = true
  ctl.autoRotateSpeed = 1.6
  ctl.touches = { ONE: TOUCH.ROTATE, TWO: TOUCH.DOLLY_PAN } // 与 touchOp 一致：一指旋转、两指缩放并平移
  ctl.addEventListener('start', () => (ctl.autoRotate = false))
  const inner = ctl as unknown as OrbitInternals
  el.removeEventListener('wheel', inner._onMouseWheel) // 滚轮改由下面统一分流

  const kinds = new WheelKind()
  let active = false
  let shown = false
  let embedded = false
  let lastWheel = -Infinity
  let lastPinch = -Infinity
  const engage = (on: boolean) => {
    active = on
    const s = on && embeddedIn(el)
    if (s !== shown) hooks.engaged((shown = s))
  }

  const onWheel = (e: WheelEvent) => {
    const mode = e.deltaMode // 先读 deltaMode（Firefox 只在这样时才按行报鼠标滚轮）
    const unit = mode === 1 ? 16 : mode === 2 ? 400 : 1
    const dx = e.deltaX * unit
    const dy = e.deltaY * unit
    const wdy = (e as WheelEvent & { wheelDeltaY?: number }).wheelDeltaY
    if (e.timeStamp - lastWheel > KIND_GAP) embedded = embeddedIn(el) // 每段开头看一次，一段之内不变
    lastWheel = e.timeStamp
    const kind = kinds.feed({ dx, dy, mode, ctrl: e.ctrlKey, shift: e.shiftKey, wdy, t: e.timeStamp })
    const act = wheel3d(kind, { active, embedded })
    if (act === 'pass') return hooks.passed()
    if (inner.state !== -1) return // 正在拖动
    e.preventDefault() // 也让抽屉的横滑切换、全站横滑守卫跳过这一下
    ctl.autoRotate = false
    if (act === 'zoom') {
      if (kind === 'pinch') lastPinch = e.timeStamp
      inner._handleMouseWheel(inner._customWheelEvent(e))
      return
    }
    const d = swipeAsDrag(dx, dy)
    const h = el.clientHeight || 1
    inner._rotateLeft(((2 * Math.PI * d.x) / h) * ctl.rotateSpeed)
    inner._rotateUp(((2 * Math.PI * d.y) / h) * ctl.rotateSpeed)
  }

  // Safari 的触控板捏合：gesturechange 的 scale 是相对起手的倍数。iOS 上两指触屏也会发它，那时交给 OrbitControls 的触屏缩放。
  const touches = new Set<number>()
  let gPrev = 1
  const onGStart = (e: Event) => {
    e.preventDefault()
    gPrev = 1
  }
  const onGChange = (e: Event) => {
    e.preventDefault()
    const sc = (e as Event & { scale: number }).scale
    if (touches.size || !(sc > 0) || e.timeStamp - lastPinch < 200) {
      gPrev = sc || 1
      return
    }
    ctl.autoRotate = false
    inner._dollyIn(gPrev / sc)
    gPrev = sc
  }

  // 双击复位（触屏）：只认单指轻点；中间有过两指就重新算
  let downs = new Map<number, Tap>()
  let multi = false
  let lastTap: Tap | null = null
  const onDown = (e: PointerEvent) => {
    if (e.pointerType !== 'touch') return engage(true) // 接管只关乎触控板；触屏不画外框
    touches.add(e.pointerId)
    downs.set(e.pointerId, { t: e.timeStamp, x: e.clientX, y: e.clientY })
    if (touches.size > 1) multi = true
  }
  const onUp = (e: PointerEvent) => {
    if (e.pointerType !== 'touch') return
    touches.delete(e.pointerId)
    const d = downs.get(e.pointerId)
    downs.delete(e.pointerId)
    const wasMulti = multi
    if (!touches.size) multi = false
    if (!d || wasMulti || e.type === 'pointercancel') {
      lastTap = null
      return
    }
    const tap = tapOf(d, { t: e.timeStamp, x: e.clientX, y: e.clientY })
    if (tap && isDoubleTap(lastTap, tap)) {
      lastTap = null
      hooks.reset()
    } else lastTap = tap
  }
  const onOutside = (e: PointerEvent) => {
    if (active && !el.contains(e.target as Node)) engage(false)
  }
  const onKey = (e: KeyboardEvent) => {
    if (e.key !== 'Escape' || !shown) return
    e.stopPropagation() // 第一下 Esc 只放开模型，不关抽屉
    e.preventDefault()
    engage(false)
  }

  el.addEventListener('wheel', onWheel, { passive: false })
  el.addEventListener('gesturestart', onGStart)
  el.addEventListener('gesturechange', onGChange)
  el.addEventListener('pointerdown', onDown, true)
  el.addEventListener('pointerup', onUp, true)
  el.addEventListener('pointercancel', onUp, true)
  document.addEventListener('pointerdown', onOutside, true)
  window.addEventListener('keydown', onKey, true)
  const dispose = () => {
    el.removeEventListener('wheel', onWheel)
    el.removeEventListener('gesturestart', onGStart)
    el.removeEventListener('gesturechange', onGChange)
    el.removeEventListener('pointerdown', onDown, true)
    el.removeEventListener('pointerup', onUp, true)
    el.removeEventListener('pointercancel', onUp, true)
    document.removeEventListener('pointerdown', onOutside, true)
    window.removeEventListener('keydown', onKey, true)
    downs = new Map()
    ctl.dispose()
  }
  return { ctl, dispose }
}

// 复位动画：从当前机位、观察点用 ease-out 插值回到加载时的取景
type Home = { pos: Vector3; target: Vector3 }
type Fly = { from: Home; to: Home; t0: number }
const FLY_MS = 320

// ---------- 动画 ----------

// Anim：一个模型的动作。按时钟给的时间摆姿势：选中的动作设好时间后 mixer.update(0)；没选动作时回到静止姿势（绑定姿势）。
class Anim {
  mixer: AnimationMixer
  clips: AnimationClip[]
  infos: ClipInfo[]
  helper: SkeletonHelper | null = null
  cur: { name: string | null; action: AnimationAction | null } = { name: null, action: null }
  constructor(
    private model: Object3D,
    clips: AnimationClip[],
    extras: unknown[],
  ) {
    this.mixer = new AnimationMixer(model)
    this.clips = clips
    this.infos = clips.map((c, i) => ({ name: c.name, duration: c.duration, fps: inferFps(c.tracks.map((k) => k.times)), loop: glbLoop(c.name, extras[i]) }))
    let bones = false
    model.traverse((o) => {
      if (o instanceof SkinnedMesh) bones = true
    })
    if (bones) {
      this.helper = new SkeletonHelper(model)
      this.helper.visible = false
    }
  }
  missing(name: string | null) {
    return !!name && !this.clips.some((c) => c.name === name)
  }
  apply(sync: AnimSync) {
    const s = sync.get()
    if (this.helper) this.helper.visible = s.skeleton
    if (s.clip !== this.cur.name) {
      this.mixer.stopAllAction()
      const clip = this.clips.find((c) => c.name === s.clip) ?? null
      const action = clip ? this.mixer.clipAction(clip) : null
      action?.play()
      this.cur = { name: s.clip, action }
      if (!action) this.rest()
    }
    const a = this.cur.action
    if (!a) return
    const dur = a.getClip().duration
    // LoopRepeat 下时间等于时长会绕回 0；不循环停在末尾时往回让一点
    a.time = Math.min(wrapTime(sync.rawAt(), dur, s.loop), Math.max(0, dur - 1e-4))
    this.mixer.update(0)
  }
  // sampleAt：临时把当前动作摆到 t 秒的姿势做点事（算摘下的挂件放哪），做完摆回来
  sampleAt(t: number, fn: () => void) {
    const a = this.cur.action
    if (!a) return
    const old = a.time
    a.time = Math.min(Math.max(0, t), Math.max(0, a.getClip().duration - 1e-4))
    this.mixer.update(0)
    fn()
    a.time = old
    this.mixer.update(0)
  }
  rest() {
    this.model.traverse((o) => {
      if (o instanceof SkinnedMesh) o.skeleton.pose()
    })
  }
  dispose() {
    this.mixer.stopAllAction()
    this.mixer.uncacheRoot(this.model)
    this.helper?.dispose()
  }
}

const coarse = typeof matchMedia !== 'undefined' && matchMedia('(pointer: coarse)').matches

function disposeTree(root: Object3D) {
  root.traverse((o) => {
    if (!(o instanceof Mesh)) return
    o.geometry.dispose()
    const ms: Material[] = Array.isArray(o.material) ? o.material : [o.material]
    for (const m of ms) {
      for (const v of Object.values(m)) if (v && typeof v === 'object' && 'isTexture' in v) (v as { dispose: () => void }).dispose()
      m.dispose()
    }
  })
}

// prepColors：顶点色材质补开 vertexColors（见文件头），返回带顶点色的网格数 / 网格总数
function prepColors(root: Object3D) {
  let meshes = 0
  let colored = 0
  root.traverse((o) => {
    if (!(o instanceof Mesh)) return
    meshes++
    if (!o.geometry.getAttribute('color')) return
    colored++
    const ms: Material[] = Array.isArray(o.material) ? o.material : [o.material]
    for (const m of ms) {
      // GLTFLoader 遇到 COLOR_0 已经会打开；个别导出器把材质共享给无顶点色的网格时这里补上
      if (!m.vertexColors) {
        m.vertexColors = true
        m.needsUpdate = true
      }
    }
  })
  return { meshes, colored }
}

// glbNodes（R-407）：模型里不带网格的节点（骨骼、空节点），按 GLB 里的原名；空节点 = 不是骨骼、自己和下面都没有网格
function glbNodes(g: GLTF) {
  const json = g.parser.json as { nodes?: { name?: string }[] }
  const nodes: NodeInfo[] = []
  const byName = new Map<string, Object3D>()
  g.scene.traverse((o) => {
    if (o === g.scene || o instanceof Mesh) return
    const idx = g.parser.associations.get(o)?.nodes
    const name = (idx !== undefined ? json.nodes?.[idx]?.name : undefined) ?? o.name
    if (!name || byName.has(name)) return
    let meshy = false
    o.traverse((c) => {
      if (c instanceof Mesh) meshy = true
    })
    const bone = o instanceof Bone
    byName.set(name, o)
    nodes.push({ name, bone, empty: !bone && !meshy })
  })
  return { nodes, byName }
}

const boxOf = (b: Box3): Box => ({ min: [b.min.x, b.min.y, b.min.z], max: [b.max.x, b.max.y, b.max.z] })

// 特效标记（R-408）：挂点处闪一个圆环，带标签时旁边写标签。元素在每帧里直接改（不重渲染），类名写在这里让样式生成得到
const MARK_RING = 'absolute -top-3.5 -left-3.5 size-7 rounded-full border-2 border-amber-400 bg-amber-300/30 shadow-[0_0_12px_rgba(251,191,36,0.9)]'
const MARK_LABEL = 'absolute top-[-9px] left-4 rounded bg-black/65 px-1.5 py-px text-[11px] leading-[18px] whitespace-nowrap text-white'

export default function Viewer3D({ url, className, sync, camSync, label, main, compose, events, topRightInset }: Props) {
  const host = useRef<HTMLDivElement>(null)
  const [state, setState] = useState<'loading' | 'ok' | 'fail'>('loading')
  const [vc, setVc] = useState('')
  const [missing, setMissing] = useState('') // 并排时这一边的 GLB 里没有当前动作
  const [engaged, setEngaged] = useState(false) // 嵌入时点开接管了触控板双指滑动
  const [nudge, setNudge] = useState(false) // 没接管时双指滑动放给了页面：提示点一下
  const [notes, setNotes] = useState<(ComposeNote | EventNote)[]>([]) // R-407：找不到挂点、素材时的提示；R-408：动作事件对不上时的提示
  const marksHost = useRef<HTMLDivElement>(null)
  const syncRef = useRef(sync)
  syncRef.current = sync
  const camSyncRef = useRef(camSync)
  camSyncRef.current = camSync
  const composeKey = JSON.stringify(compose ?? [])
  const composeRef = useRef<ComposeItem[]>([])
  composeRef.current = compose ?? []
  const eventsKey = JSON.stringify(events ?? {})
  const eventsRef = useRef<ClipEvents>({})
  eventsRef.current = events ?? {}

  useEffect(() => {
    const el = host.current
    if (!el) return
    setState('loading')
    const renderer = new WebGLRenderer({ antialias: true, alpha: true, preserveDrawingBuffer: true })
    renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2))
    renderer.outputColorSpace = SRGBColorSpace
    renderer.domElement.style.cssText = 'display:block;width:100%;height:100%;touch-action:none'
    el.appendChild(renderer.domElement)

    const scene = new Scene()
    const cam = new PerspectiveCamera(32, 1, 0.01, 100)
    scene.add(new HemisphereLight(0xffffff, 0x9a9080, 1.4))
    scene.add(new AmbientLight(0xffffff, 0.25))
    const key = new DirectionalLight(0xffffff, 2.2)
    key.position.set(3, 5, 4)
    scene.add(key)
    const fill = new DirectionalLight(0xfff0dd, 0.8)
    fill.position.set(-4, 2, -3)
    scene.add(fill)

    let home: Home | null = null
    let homeDist = 0
    let fly: Fly | null = null
    let nudgeTimer = 0
    let syncingCam = false
    const viewerId = `${url}#${Math.random().toString(36).slice(2, 8)}`
    const { ctl, dispose: disposeControls } = setupControls(cam, renderer.domElement, {
      engaged: setEngaged,
      passed: () => {
        setNudge(true)
        window.clearTimeout(nudgeTimer)
        nudgeTimer = window.setTimeout(() => setNudge(false), 2400)
      },
      reset: () => {
        if (!home) return
        ctl.autoRotate = false
        fly = { from: { pos: cam.position.clone(), target: ctl.target.clone() }, to: home, t0: performance.now() }
      },
    })
    if (camSyncRef.current) ctl.autoRotate = false
    const onCamChange = () => {
      const cs = camSyncRef.current
      if (!cs || syncingCam || !(homeDist > 0)) return
      const offset = cam.position.clone().sub(ctl.target)
      const len = offset.length()
      if (!(len > 1e-6)) return
      offset.divideScalar(len)
      cs.publish(viewerId, {
        dir: [offset.x, offset.y, offset.z],
        zoom: len / homeDist,
        pan: [ctl.target.x / homeDist, ctl.target.y / homeDist, ctl.target.z / homeDist],
      })
    }
    ctl.addEventListener('change', onCamChange)
    const unsubCam = camSyncRef.current?.subscribe((pose, from) => {
      if (from === viewerId || !(homeDist > 0)) return
      syncingCam = true
      ctl.autoRotate = false
      fly = null
      ctl.target.set(pose.pan[0] * homeDist, pose.pan[1] * homeDist, pose.pan[2] * homeDist)
      const r = Math.max(ctl.minDistance, Math.min(ctl.maxDistance, pose.zoom * homeDist))
      cam.position.set(ctl.target.x + pose.dir[0] * r, ctl.target.y + pose.dir[1] * r, ctl.target.z + pose.dir[2] * r)
      ctl.update()
      syncingCam = false
    })

    const size = () => {
      const w = el.clientWidth || 1
      const h = el.clientHeight || 1
      renderer.setSize(w, h, false)
      cam.aspect = w / h
      cam.updateProjectionMatrix()
    }
    size()
    const ro = new ResizeObserver(size)
    ro.observe(el)

    // 看不见时（切到别的视图、页面在后台）不画，省电
    let visible = true
    const io = new IntersectionObserver((es) => (visible = es.some((e) => e.isIntersecting)))
    io.observe(el)
    let anim: Anim | null = null
    let unregister: (() => void) | null = null
    let miss = ''
    renderer.setAnimationLoop(() => {
      if (!visible || document.hidden) return
      const sy = syncRef.current
      if (anim && sy) {
        anim.apply(sy)
        const m = anim.missing(sy.get().clip) ? (sy.get().clip ?? '') : ''
        if (m !== miss) setMissing((miss = m))
      }
      composeTick()
      if (fly) {
        const k = Math.min(1, (performance.now() - fly.t0) / FLY_MS)
        const e = 1 - (1 - k) ** 3
        cam.position.lerpVectors(fly.from.pos, fly.to.pos, e)
        ctl.target.lerpVectors(fly.from.target, fly.to.target, e)
        if (k === 1) fly = null
      }
      ctl.update()
      markTick()
      renderer.render(scene, cam)
    })

    // 组合预览（R-407）：挂件挂在挂点节点下面，跟着动作走；参照和主模型放在同一个 stage 里，取景只按主模型（R-414）
    const stage = new Group()
    const refsGroup = new Group()
    const attached: { item: ComposeItem; obj: Object3D; node: Object3D }[] = []
    let sockets = new Map<string, Object3D>()
    const axes = new AxesHelper(1)
    axes.visible = false
    axes.renderOrder = 999
    for (const m of [axes.material].flat()) m.depthTest = false
    let axesLen = 1
    const wp = new Vector3()
    const wq = new Quaternion()
    const ws = new Vector3()
    // 动作事件（R-408）：写了 attach / detach 的动作里，挂件按时间挂在挂点上或放在地面上（位置取决定它摘下的那个事件那一刻挂点正下方）
    let floorY = 0
    const ground = new Map<string, { p: Vector3; q: Quaternion; s: Vector3 }>()
    const inv = new Matrix4()
    const lm = new Matrix4()
    const groundAt = (clip: string, item: ComposeItem, node: Object3D, at: number) => {
      const key = `${clip}|${item.name}|${at}`
      let g = ground.get(key)
      if (g || !anim) return g
      anim.sampleAt(at, () => {
        stage.updateMatrixWorld(true)
        inv.copy(stage.matrixWorld).invert()
        lm.multiplyMatrices(inv, node.matrixWorld)
        const p = new Vector3()
        const q = new Quaternion()
        const sc = new Vector3()
        lm.decompose(p, q, sc)
        const yaw = new Euler().setFromQuaternion(q, 'YXZ').y
        g = { p: new Vector3(p.x, floorY, p.z), q: new Quaternion().setFromEuler(new Euler(0, yaw, 0)), s: sc }
      })
      if (g) ground.set(key, g)
      return g
    }
    const place = (a: { item: ComposeItem; obj: Object3D; node: Object3D }, g: { p: Vector3; q: Quaternion; s: Vector3 } | undefined) => {
      if (!g) {
        if (a.obj.parent !== a.node) {
          a.node.add(a.obj)
          a.obj.position.set(0, 0, 0)
          a.obj.quaternion.identity()
          a.obj.scale.set(1, 1, 1)
        }
        return
      }
      if (a.obj.parent !== stage) stage.add(a.obj)
      a.obj.position.copy(g.p)
      a.obj.quaternion.copy(g.q)
      a.obj.scale.copy(g.s)
    }
    const composeTick = () => {
      const sy = syncRef.current
      const s = sy?.get()
      const clip = anim && s && !anim.missing(s.clip) ? s.clip : null
      const evs = clip ? eventsRef.current[clip] : undefined
      const now = anim?.cur.action?.time ?? 0
      for (const a of attached) {
        const ph = evs ? attachPhase(evs, a.item.name || a.item.socket || '', now) : null
        if (!ph || !clip) {
          place(a, undefined)
          a.obj.visible = attachShown(a.item, clip, s ? s.attach : true)
          continue
        }
        a.obj.visible = s ? s.attach : true
        place(a, ph.on ? undefined : groundAt(clip, a.item, a.node, ph.at))
      }
      refsGroup.visible = s ? s.refs : true
      const node = s?.socket ? sockets.get(s.socket) : undefined
      axes.visible = !!node
      if (node) {
        node.updateWorldMatrix(true, false)
        node.matrixWorld.decompose(wp, wq, ws)
        axes.position.copy(wp)
        axes.quaternion.copy(wq)
        axes.scale.setScalar(axesLen)
      }
    }

    // 特效标记（R-408）：按动作时间算，事件后闪 0.5 秒；投影到画面上，用 HTML 画圆环和标签
    const markEls = new Map<string, HTMLDivElement>()
    const mp = new Vector3()
    const markTick = () => {
      const hostEl = marksHost.current
      if (!hostEl) return
      const s = syncRef.current?.get()
      const clip = anim && s && !anim.missing(s.clip) ? s.clip : null
      const live = new Set<string>()
      if (clip && anim?.cur.action) {
        const w = hostEl.clientWidth
        const h = hostEl.clientHeight
        for (const { e, i, k } of flashes(eventsRef.current[clip], anim.cur.action.time)) {
          const node = e.socket ? sockets.get(e.socket) : undefined
          if (!node) continue
          node.updateWorldMatrix(true, false)
          mp.setFromMatrixPosition(node.matrixWorld).project(cam)
          if (mp.z > 1) continue
          const key = `${clip}:${i}`
          live.add(key)
          let el = markEls.get(key)
          if (!el) {
            el = document.createElement('div')
            el.className = 'absolute'
            el.dataset.mark = e.socket
            const ring = document.createElement('div')
            ring.className = MARK_RING
            el.appendChild(ring)
            if (e.label) {
              const tag = document.createElement('span')
              tag.className = MARK_LABEL
              tag.textContent = e.label
              el.appendChild(tag)
            }
            hostEl.appendChild(el)
            markEls.set(key, el)
          }
          el.style.left = `${((mp.x + 1) / 2) * w}px`
          el.style.top = `${((1 - mp.y) / 2) * h}px`
          el.style.opacity = String(1 - k * 0.7)
          ;(el.firstChild as HTMLElement).style.transform = `scale(${0.6 + k * 0.9})`
        }
      }
      for (const [key, el] of markEls)
        if (!live.has(key)) {
          el.remove()
          markEls.delete(key)
        }
    }

    let alive = true
    // 加速地址上取不到时（R-369）换回主地址再取一次；取不到时给 null
    const fetchGlb = (u: string): Promise<GLTF | null> =>
      new Promise((resolve) => {
        const go = (x: string, retry: boolean) =>
          new GLTFLoader().load(x, resolve, undefined, () => {
            const back = retry ? accel.failed(x) : null
            if (alive && back) go(back, false)
            else resolve(null)
          })
        go(u, true)
      })

    const items = composeRef.current
    void (async () => {
      const [g, ...parts] = await Promise.all([fetchGlb(url), ...items.map((x) => (x.file && x.kind !== 'sound' ? fetchGlb(fileUrl(x.file.id)) : Promise.resolve(null)))])
      if (!alive) {
        for (const x of [g, ...parts]) if (x) disposeTree(x.scene)
        return
      }
      if (!g) {
        for (const x of parts) if (x) disposeTree(x.scene)
        setState('fail')
        return
      }
      const model = g.scene
      const { colored, meshes } = prepColors(model)
      setVc(`${colored}/${meshes}`)
      stage.add(model)
      // 动作动画（R-392）：GLB 里有动作、或有骨骼时报给时钟；循环标记读动画的 extras（GLTFLoader 不放进 clip）。挂件挂上之前建，骨骼显示只画本模型的
      const sy = syncRef.current
      if (sy) {
        const extras = ((g.parser.json as { animations?: { extras?: unknown }[] }).animations ?? []).map((x) => x.extras)
        anim = new Anim(model, g.animations, extras)
        if (anim.helper) scene.add(anim.helper)
      }
      // 挂点：模型里的骨骼和空节点，按 GLB 里的原名（GLTFLoader 会把名字里的 . : / 等去掉）
      const info = glbNodes(g)
      sockets = info.byName
      const notes: (ComposeNote | EventNote)[] = composeNotes(items)
      model.updateMatrixWorld(true)
      const mainBox = new Box3().setFromObject(model)
      const msize = mainBox.getSize(new Vector3())
      axesLen = Math.max(msize.x, msize.y, msize.z) * 0.4 || 0.3
      const placed = mainBox.clone()
      items.forEach((x, i) => {
        const part = parts[i]
        if (x.kind === 'sound') return // 音效由播放控件放
        if (x.file && !part) notes.push({ kind: 'load', asset: targetOf(x) })
        if (!part) return
        prepColors(part.scene)
        if (x.kind === 'attach') {
          const node = x.socket ? sockets.get(x.socket) : undefined
          if (!node) {
            notes.push({ kind: 'socket', name: x.name || x.socket || '', socket: x.socket ?? '' })
            disposeTree(part.scene)
            return
          }
          node.add(part.scene)
          attached.push({ item: x, obj: part.scene, node })
          return
        }
        // 参照：原点放在 refPosition 算出的位置（相对主模型原点），自动摆放时依次往右排
        const rb = new Box3().setFromObject(part.scene)
        const at = refPosition(boxOf(placed), boxOf(rb), x.offset)
        part.scene.position.set(at[0], at[1], at[2])
        refsGroup.add(part.scene)
        if (!x.offset) placed.union(rb.translate(new Vector3(at[0], at[1], at[2])))
      })
      stage.add(refsGroup)
      floorY = mainBox.min.y
      const evs = eventsRef.current
      if (anim) notes.push(...eventNotes(evs, anim.infos, new Set(items.filter((x) => x.kind === 'attach').map((x) => x.name || x.socket || '')), new Set(sockets.keys())))
      setNotes(notes)
      composeTick()
      // 取景（R-414）：只按主模型本身居中、定距离，不算参照和挂件——参照默认不显示，打开后摆在旁边，视角中心不动；
      // 最远能拉到把参照也装进画面
      stage.updateMatrixWorld(true)
      const c = mainBox.getCenter(new Vector3())
      const m = Math.max(msize.x, msize.y, msize.z) || 1
      const all = new Box3().setFromObject(stage)
      const reach = Math.max(all.max.clone().sub(c).length(), all.min.clone().sub(c).length()) * 2
      stage.position.sub(c)
      scene.add(stage)
      scene.add(axes)
      const dist = (m / (2 * Math.tan((cam.fov * Math.PI) / 360))) * 1.55
      cam.position.set(dist * 0.75, dist * 0.45, dist * 0.9)
      cam.near = dist / 100
      cam.far = dist * 100
      cam.updateProjectionMatrix()
      ctl.target.set(0, 0, 0)
      ctl.minDistance = dist * 0.2
      ctl.maxDistance = Math.max(dist * 5, (reach / m) * dist * 1.2)
      ctl.update()
      home = { pos: cam.position.clone(), target: ctl.target.clone() }
      homeDist = home.pos.distanceTo(home.target)
      const existingPose = camSyncRef.current?.latest()
      if (existingPose && homeDist > 0) {
        syncingCam = true
        ctl.target.set(existingPose.pan[0] * homeDist, existingPose.pan[1] * homeDist, existingPose.pan[2] * homeDist)
        const r = Math.max(ctl.minDistance, Math.min(ctl.maxDistance, existingPose.zoom * homeDist))
        cam.position.set(ctl.target.x + existingPose.dir[0] * r, ctl.target.y + existingPose.dir[1] * r, ctl.target.z + existingPose.dir[2] * r)
        ctl.update()
        syncingCam = false
      }
      if (sy && anim && (anim.clips.length || anim.helper || info.nodes.length || items.length || Object.keys(evs).length))
        unregister = sy.register({ id: url, main, label, clips: anim.infos, skeleton: !!anim.helper, canvas: () => renderer.domElement, nodes: info.nodes, compose: items, events: evs })
      setState('ok')
    })()

    return () => {
      alive = false
      renderer.setAnimationLoop(null)
      unregister?.()
      anim?.dispose()
      ro.disconnect()
      io.disconnect()
      window.clearTimeout(nudgeTimer)
      unsubCam?.()
      ctl.removeEventListener('change', onCamChange)
      disposeControls()
      for (const el of markEls.values()) el.remove()
      disposeTree(stage)
      renderer.dispose()
      renderer.domElement.remove()
    }
  }, [url, label, main, composeKey, eventsKey])

  return (
    <div className={className} data-no-drag="" data-vertex-colors={vc || undefined} data-engaged={engaged || undefined}>
      <div ref={host} className="absolute inset-0 touch-none" />
      {state !== 'ok' && (
        <div className="pointer-events-none absolute inset-0 flex items-center justify-center gap-2 text-sm text-fg-3">
          {state === 'loading' && <Loader2 className="size-4 animate-spin" />}
          {state === 'loading' ? t.asset.loading3d : t.asset.fail3d}
        </div>
      )}
      <div ref={marksHost} className="pointer-events-none absolute inset-0 overflow-hidden rounded-[inherit]" data-marks="" />
      {engaged && <div className="pointer-events-none absolute inset-0 rounded-[inherit] ring-2 ring-accent/70 ring-inset" />}
      {state === 'ok' && (
        <div className={cx('pointer-events-none absolute right-3 bottom-2.5 text-[11px]', nudge && !engaged ? 'text-fg-2' : 'text-fg-3')} data-hint3d="">
          {coarse ? t.asset.hint3dTouch : nudge && !engaged ? t.asset.hint3dNudge : t.asset.hint3d}
        </div>
      )}
      {state === 'ok' && notes.length > 0 && (
        <ul className={cx('pointer-events-none absolute right-2 flex max-w-[min(72%,360px)] flex-col items-end gap-1', topRightInset ? 'top-11' : 'top-2')} data-compose-notes="">
          {notes.map((n, i) => (
            <li key={i} className="rounded bg-surface/85 px-1.5 py-0.5 text-right text-[12px] leading-[18px] text-wait shadow-sm backdrop-blur">
              {t.asset.compose.note(n)}
            </li>
          ))}
        </ul>
      )}
      {label && <span className="pointer-events-none absolute top-2 left-2 rounded bg-black/55 px-1.5 py-0.5 font-mono text-[11px] text-white">{label}</span>}
      {state === 'ok' && missing && (
        <div className="pointer-events-none absolute inset-x-3 top-9 text-center text-[12px] text-wait" data-anim-missing="">
          {t.asset.anim.missingHere(missing)}
        </div>
      )}
    </div>
  )
}
