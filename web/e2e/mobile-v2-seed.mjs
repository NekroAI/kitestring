// 隔离测试 Hub 的可重复测试数据夹具（Mobile V2 验收与性能基准用）。
// 用法：HUB=http://127.0.0.1:17410 DB=/tmp/ks-m2/hub.db PASSWORD=test-pass-123 SCALE=small node web/e2e/mobile-v2-seed.mjs
// 仅面向隔离测试实例，不读写真实用户库或真实账号。

import { execFileSync } from 'node:child_process'
import { writeFileSync } from 'node:fs'

const HUB = (process.env.HUB || 'http://127.0.0.1:17410').replace(/\/$/, '')
const DB = process.env.DB || ''
const PASSWORD = process.env.PASSWORD || 'test-pass-123'
const SCALE = process.env.SCALE === 'stress' ? 'stress' : 'small'
const OUT = process.env.SEED_OUT || process.env.OUT || ''

if (!DB) {
  console.error('Missing DB env (path to isolated sqlite hub.db)')
  process.exit(1)
}

// 最小合法 PNG（64x40 暖纸色纯图，用于老式证据截图、结构化证据附图、消息附图）
function makePng(r = 225, g = 212, b = 190) {
  // 预编码 4x4 合法 PNG，小巧且无需外部依赖；按 RGB 替换 PLTE 或直接用预置 1x1 / 8x8 PNG
  // 使用标准 zlib 压缩生成 320x180 简单条纹 PNG，便于验证真实尺寸与图片加载变高
  const w = 320
  const h = 180
  const raw = Buffer.alloc((w * 3 + 1) * h)
  for (let y = 0; y < h; y++) {
    const row = y * (w * 3 + 1)
    raw[row] = 0
    for (let x = 0; x < w; x++) {
      const off = row + 1 + x * 3
      const stripe = (y >> 4) % 2 === 0 ? 0 : -12
      raw[off] = Math.max(0, Math.min(255, r + stripe))
      raw[off + 1] = Math.max(0, Math.min(255, g + stripe))
      raw[off + 2] = Math.max(0, Math.min(255, b + stripe))
    }
  }
  const { deflateSync } = awaitZlib
  const idat = deflateSync(raw)
  const crcTable = new Uint32Array(256)
  for (let i = 0; i < 256; i++) {
    let c = i
    for (let k = 0; k < 8; k++) c = (c & 1) ? 0xedb88320 ^ (c >>> 1) : c >>> 1
    crcTable[i] = c >>> 0
  }
  const crc32 = (buf) => {
    let c = 0xffffffff
    for (let i = 0; i < buf.length; i++) c = crcTable[(c ^ buf[i]) & 0xff] ^ (c >>> 8)
    return (c ^ 0xffffffff) >>> 0
  }
  const chunk = (type, data) => {
    const t = Buffer.from(type, 'ascii')
    const len = Buffer.alloc(4)
    len.writeUInt32BE(data.length, 0)
    const body = Buffer.concat([t, data])
    const crc = Buffer.alloc(4)
    crc.writeUInt32BE(crc32(body), 0)
    return Buffer.concat([len, body, crc])
  }
  const ihdr = Buffer.alloc(13)
  ihdr.writeUInt32BE(w, 0)
  ihdr.writeUInt32BE(h, 4)
  ihdr[8] = 8
  ihdr[9] = 2 // RGB
  const sig = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10])
  return Buffer.concat([sig, chunk('IHDR', ihdr), chunk('IDAT', idat), chunk('IEND', Buffer.alloc(0))])
}
const awaitZlib = await import('node:zlib')

let cookie = ''
async function req(method, path, body, headers = {}) {
  const res = await fetch(HUB + path, {
    method,
    headers: {
      ...(body !== undefined && !(body instanceof FormData) ? { 'Content-Type': 'application/json' } : {}),
      ...(cookie ? { Cookie: cookie } : {}),
      ...headers,
    },
    body: body === undefined ? undefined : body instanceof FormData ? body : JSON.stringify(body),
  })
  const sc = res.headers.get('set-cookie')
  if (sc) cookie = sc.split(';')[0]
  const text = await res.text()
  let data
  try {
    data = text ? JSON.parse(text) : null
  } catch {
    data = text
  }
  if (!res.ok) throw new Error(`${method} ${path} -> ${res.status}: ${typeof data === 'string' ? data : JSON.stringify(data)}`)
  return data
}

function sql(stmt) {
  execFileSync('sqlite3', [DB, stmt], { stdio: 'pipe' })
}

// 1. 初始化并登录
const auth = await req('GET', '/api/auth/status')
if (!auth.initialized) {
  await req('POST', '/api/auth/setup', { password: PASSWORD })
}
await req('POST', '/api/auth/login', { password: PASSWORD })

// 2. 创建测试设备以拿到合法 agent token
const dev = await req('POST', '/api/devices', { name: 'test-mac-mini' })
const devId = dev.device.id
const agentHdr = { Authorization: `Bearer ${dev.token}` }

// 3. 在隔离库写入项目、工作空间、在线设备与测试会话
const nowIso = new Date().toISOString()
const earlierIso = new Date(Date.now() - 25 * 60_000).toISOString()
const projA = 'proj-mobile-v2-alpha'
const projB = 'proj-mobile-v2-beta'
const sessPm = 'claude:test-pm-alpha'
const sessDev = 'claude:test-dev-alpha'
const sessRev = 'codex:test-rev-alpha'
const sessAide = 'claude:test-aide-alpha'
const sessBeta = 'claude:test-dev-beta'

sql(`
UPDATE devices SET online = 1, last_seen = '${nowIso}' WHERE id = '${devId}';
INSERT OR REPLACE INTO projects (id, name, remote, created_at) VALUES
  ('${projA}', 'kitestring-demo', 'github.com/example/kitestring-demo', '${earlierIso}'),
  ('${projB}', 'nebula-demo', 'github.com/example/nebula-demo', '${earlierIso}');
INSERT OR REPLACE INTO sessions (key, tool, session_id, device_id, project_id, model, cwd, branch, state, state_detail, last_prompt, summary, state_since, turns, started_at, last_active_at, title) VALUES
  ('${sessPm}', 'claude', 'test-pm-alpha', '${devId}', '${projA}', 'claude-sonnet-4-6', '/tmp/demo/alpha', 'main', 'parked', '', '统筹移动端第二版验证任务', '主调度正在跟进移动端第二版任务队列', '${earlierIso}', 6, '${earlierIso}', '${nowIso}', '主调度 Alpha'),
  ('${sessDev}', 'claude', 'test-dev-alpha', '${devId}', '${projA}', 'claude-opus-4-6', '/tmp/demo/alpha', 'feat/mobile-v2', 'running', '编写视口管理器与滚动恢复', '实现独立移动端外壳并验证 20 次键盘循环', '正在实施移动端第二版外壳与需求详情链路', '${nowIso}', 12, '${earlierIso}', '${nowIso}', '开发 Alpha'),
  ('${sessRev}', 'codex', 'test-rev-alpha', '${devId}', '${projA}', 'gpt-5.4', '/tmp/demo/alpha', 'feat/mobile-v2', 'parked', '', '核对需求证据与键盘回归轨迹', '评审会话待命中', '${earlierIso}', 3, '${earlierIso}', '${nowIso}', '评审 Alpha'),
  ('${sessAide}', 'claude', 'test-aide-alpha', '${devId}', '${projA}', 'claude-sonnet-4-6', '/tmp/demo/alpha', 'main', 'idle', '', '整理待处理摘要', '主助理待命中', '${earlierIso}', 4, '${earlierIso}', '${nowIso}', '主助理 Alpha'),
  ('${sessBeta}', 'claude', 'test-dev-beta', '${devId}', '${projB}', 'claude-sonnet-4-6', '/tmp/demo/beta', 'main', 'running', '处理 Nebula 接口', '验证跨项目切换与范围筛选', '处理 Nebula 演示项目任务', '${nowIso}', 5, '${earlierIso}', '${nowIso}', '开发 Beta');
`)

for (const [key, role, name] of [
  [sessPm, 'pm', '调度一号'],
  [sessDev, 'dev', '开发一号'],
  [sessRev, 'reviewer', '评审一号'],
  [sessAide, 'aide', '助理一号'],
  [sessBeta, 'dev', '开发二号'],
]) {
  await req('POST', '/api/agent/sessions/role', { session_key: key, role, name }, agentHdr)
}

// 插入多轮会话事件用于会话分页与时间线测试
const evRows = []
const turnCount = SCALE === 'stress' ? 60 : 18
for (let i = 0; i < turnCount; i++) {
  const t0 = new Date(Date.now() - (turnCount - i) * 90_000).toISOString()
  const t1 = new Date(Date.now() - (turnCount - i) * 90_000 + 30_000).toISOString()
  const p = JSON.stringify({ prompt: `第 ${i + 1} 轮验证输入：核对滚动与键盘行为，避免页面跳动。` }).replace(/'/g, "''")
  const r = JSON.stringify({ last_assistant_message: `第 ${i + 1} 轮已完成检查，确认正文滚动区稳定、底栏无遮挡。` }).replace(/'/g, "''")
  evRows.push(`('ev-p-${i}', '${devId}', '${sessDev}', 'UserPromptSubmit', '${t0}', '${p}')`)
  evRows.push(`('ev-s-${i}', '${devId}', '${sessDev}', 'Stop', '${t1}', '${r}')`)
}
sql(`INSERT OR IGNORE INTO events (id, device_id, session_key, name, time, payload) VALUES ${evRows.join(',')};`)

// 创建工作空间
const space = await req('POST', '/api/spaces', { name: '移动端协作空间', description: '包含两个演示项目的协同工作空间' })
await req('POST', `/api/spaces/${space.id}/projects`, { project_id: projA })
await req('POST', `/api/spaces/${space.id}/projects`, { project_id: projB })

// 上传测试图片（用于新旧两类证据、消息附图、资源）
async function uploadImage(name, r, g, b) {
  const fd = new FormData()
  fd.append('file', new Blob([makePng(r, g, b)], { type: 'image/png' }), name)
  return req('POST', '/api/files', fd)
}
const imgStruct = await uploadImage('evidence-structured.png', 180, 205, 224)
const imgLegacy1 = await uploadImage('evidence-legacy-1.png', 225, 205, 185)
const imgLegacy2 = await uploadImage('evidence-legacy-2.png', 200, 222, 204)
const imgChat = await uploadImage('discuss-sample.png', 214, 198, 226)

// 4. 创建需求集合：小集 33 条，压力集 320 条
const totalReqs = SCALE === 'stress' ? 320 : 33
const createdReqs = []
const statuses = ['review', 'in_progress', 'ready', 'blocked', 'draft', 'done', 'shelved']

for (let i = 1; i <= totalReqs; i++) {
  let status = 'in_progress'
  if (i <= 5) status = 'review'
  else if (i <= 14) status = 'in_progress'
  else if (i <= 21) status = 'ready'
  else if (i <= 24) status = 'blocked'
  else if (i <= 28) status = 'draft'
  else if (i <= 31) status = 'done'
  else if (i <= 33) status = 'shelved'
  else status = statuses[i % statuses.length]

  const isLong = i === 1 || i === 2 || i === 17 || i % 11 === 0
  const projectId = i % 5 === 0 ? projB : projA
  const detail = isLong
    ? [
        `## 需求说明 #${i}`,
        '本条需求用于验证移动端的长文滚动、结构化与老式证据、留言输入和键盘开合稳定性。',
        '',
        '### 核查要点',
        '- 正文保持浏览器原生滚动，不挂载阻塞式文档 touchmove 监听。',
        '- 软键盘弹起与收起期间，顶栏相对可见区稳定，输入栏紧贴可见底边。',
        '- 从列表深处点开后返回，原列表滚动位置与条目偏移保持稳定。',
        '',
        '```ts',
        'export function viewportInset(layoutH: number, vvH: number, vvTop: number) {',
        '  return Math.max(0, Math.round(layoutH - vvTop - vvH))',
        '}',
        '```',
        '',
        '补充段落：'.repeat(16) + '结束。',
      ].join('\n')
    : `演示需求 #${i}：覆盖 ${status} 状态的移动端列表与详情交互。`

  const r = await req('POST', '/api/requirements', {
    title: i === 1 ? '移动端独立外壳与结构化证据验收' : i === 2 ? '老式文字加截图证据兼容验证' : i === 17 ? '列表深处需求详情与留言键盘稳定性' : `测试需求 #${i}（${status}）`,
    detail,
    acceptance: `1. 在 390x844 与横屏下内容可读无遮挡\n2. 键盘开合 20 次无跳动与累计漂移\n3. 撤销与草稿语义完整保留`,
    priority: i <= 3 ? 'P0' : i % 3 === 0 ? 'P1' : 'P2',
    status,
    project_id: projectId,
    source: 'mobile-v2-fixture',
  })
  createdReqs.push(r)
}

// 关联会话到前几条需求
await req('POST', `/api/requirements/${createdReqs[0].code}/links`, { session_key: sessDev })
await req('POST', `/api/requirements/${createdReqs[1].code}/links`, { session_key: sessDev })
await req('POST', `/api/requirements/${createdReqs[16].code}/links`, { session_key: sessDev })

// 给 R-1 挂结构化证据（含 blocks + images），给 R-2 挂老式文字加图片证据，给 R-3..R-5 挂待验收证据
await req(
  'POST',
  `/api/agent/requirements/${createdReqs[0].code}/evidence`,
  {
    kind: 'test',
    session_key: sessDev,
    verdict: '结构化证据与主流程回归通过',
    blocks: [
      { type: 'checklist', title: '自动核验', items: [{ label: '视口几何单测', status: 'pass' }, { label: '滚动锚点恢复', status: 'pass' }, { label: '无阻塞监听', status: 'pass' }] },
      { type: 'metrics', title: '指标对照', items: [{ label: '键盘漂移', value: '0 px' }, { label: '锚点误差', value: '<= 1 px' }] },
    ],
    images: [{ id: imgStruct.id, title: '主屏独立模式布局示意', boxes: [{ x: 0.1, y: 0.12, w: 0.8, h: 0.25, label: '稳定顶栏' }] }],
    details: '完整执行日志：'.repeat(30),
  },
  agentHdr,
)

// 老式证据：纯 summary 文本 + files 附图，不含 verdict/blocks
await req(
  'POST',
  `/api/agent/requirements/${createdReqs[1].code}/evidence`,
  {
    kind: 'screenshot',
    session_key: sessDev,
    summary: '老格式证据正文：这是仅由一段说明文字加上两张截图组成的传统证据，用于确保老需求在移动端完整展示，图片可点开大图查看、缩放与标注。\n\n第二段说明：返回列表后原位置保持不变。',
    files: [imgLegacy1.id, imgLegacy2.id],
  },
  agentHdr,
)

for (const idx of [2, 3, 4]) {
  await req(
    'POST',
    `/api/agent/requirements/${createdReqs[idx].code}/evidence`,
    {
      kind: 'test',
      session_key: sessDev,
      verdict: `待验收需求 ${createdReqs[idx].code} 已提交完整材料`,
      summary: `用于连续审批队列与 3 秒撤销验证（${createdReqs[idx].code}）。`,
      files: [imgLegacy1.id],
    },
    agentHdr,
  )
}

// 给 R-17 加几条历史留言，方便打开后测试留言与滚动
await req('POST', `/api/requirements/${createdReqs[16].code}/notes`, { comment: '历史留言 1：请确认列表深处进入后返回原位置。' })
await req('POST', `/api/requirements/${createdReqs[16].code}/notes`, { comment: '历史留言 2：请确认键盘弹起后输入框紧贴可见底边。' })

// 给 R-4 做一次退回再提交历史（测试作废证据与退回状态）
await req('POST', '/api/reviews', { items: [{ ref: createdReqs[3].code, verdict: 'revise', comment: '历史退回意见：请补充横向布局检查。' }] })
await req('PUT', `/api/requirements/${createdReqs[3].code}`, { title: createdReqs[3].title, status: 'review', priority: createdReqs[3].priority, project_id: createdReqs[3].project_id })

// 5. 创建多种决策：批准类、选项类、多点决策
const decApprove = await req(
  'POST',
  '/api/agent/decisions',
  {
    session_key: sessDev,
    question: '是否确认移动端采用独立外壳，并用显式操作替代左滑手势？',
    context: '独立外壳可消除文档滚动与固定弹层冲突，提升滚动跟手度与键盘稳定性。',
    approval: true,
    risk: 'medium',
  },
  agentHdr,
)

const decChoice = await req(
  'POST',
  '/api/agent/decisions',
  {
    session_key: sessPm,
    question: '移动端列表默认采用哪种条目密度？',
    options: ['标准舒适（固定高度、44px 热区）', '紧凑密度（同屏更多条目）'],
    recommended_option: 1,
    context: '标准舒适模式在触屏上更不易误触。',
  },
  agentHdr,
)

const decPoints = await req(
  'POST',
  '/api/agent/decisions',
  {
    session_key: sessPm,
    question: '请逐点确认以下两项移动端交互策略',
    points: [
      {
        question: '1. 状态页签切换方式',
        desc: '控制移动端需求池状态切换手势，避免和系统返回冲突。',
        options: [
          { label: '仅页签条原生横滚', desc: '整页保持原生纵向滚动', recommended: true },
          { label: '保留整页横滑', desc: '可能与返回手势冲突', recommended: false },
        ],
      },
      {
        question: '2. 详情连续切换策略',
        desc: '控制审批和需求详情翻页时的 DOM 挂载规模。',
        options: [
          { label: '按钮切换并预取邻项数据', desc: '仅挂当前详情页', recommended: true },
          { label: '同时预挂载三页', desc: '内存与布局开销更高', recommended: false },
        ],
      },
    ],
  },
  agentHdr,
)

// 6. 创建计划（带阶段）
const plan = await req('POST', '/api/plans', {
  title: '移动端第二版全站升级计划',
  goal: '完成移动端独立外壳、键盘视口管理、滚动锚点恢复与全站迁移。',
  project_id: projA,
  start: true,
  stages: [
    { title: '核心骨架与需求链路', requirements: [{ ref: createdReqs[0].code }, { ref: createdReqs[1].code }] },
    { title: '全站迁移与性能优化', requirements: [{ ref: createdReqs[2].code }, { ref: createdReqs[16].code }] },
  ],
})

// 7. 创建团队消息（通讯页测试）
await req('POST', '/api/agent/team/tell', { session_key: sessPm, to: 'dev', text: '请优先验证移动端需求列表滚动与详情留言键盘开合。', requirement: createdReqs[0].code }, agentHdr)
await req('POST', '/api/agent/team/tell', { session_key: sessDev, to: 'pm', text: '收到，已完成基线采集并准备搭建移动端独立外壳。', requirement: createdReqs[0].code }, agentHdr)

// 8. 创建分享（普通只读+可留言分享，以及带密码的分享）
const sharePublic = await req('POST', '/api/shares', {
  name: '移动端第二版公开演示分享',
  project_id: projA,
  allow_download: true,
  items: [
    { kind: 'plan', ref: plan.code, auto: true },
    { kind: 'req', ref: createdReqs[0].code },
    { kind: 'req', ref: createdReqs[1].code },
  ],
  links: ['外部评审访客'],
})

const sharePwd = await req('POST', '/api/shares', {
  name: '密码保护演示分享',
  project_id: projA,
  password: 'guest-pass-456',
  items: [{ kind: 'req', ref: createdReqs[0].code }],
  links: ['密码访客'],
})

// 访客发一条留言到公开分享（验证待收访客留言）
const guestToken = sharePublic.links[0].token
const guestPwdToken = sharePwd.links[0].token
await req('POST', `/api/share/${encodeURIComponent(guestToken)}/comments`, {
  target_kind: 'req',
  target_ref: createdReqs[0].code,
  text: '访客留言：结构化证据显示清晰，希望确认横屏输入框不遮挡。',
})

// 9. 创建讨论（通过申请 + 批准）并写入多页历史消息
const discReq = await req(
  'POST',
  '/api/agent/discussions/request',
  {
    session_key: sessPm,
    title: '移动端滚动与键盘联调讨论',
    reason: '与外部评审共同核对移动端体验细节',
    bg_public: '本讨论用于核对移动端滚动、软键盘与消息历史分页表现。',
    bg_internal: '内部背景：保持测试数据隔离。',
    item_refs: [createdReqs[0].code, createdReqs[1].code],
    sessions: [sessPm, sessDev],
    shared_invite: true,
  },
  agentHdr,
)
const discId = discReq.id
await req('POST', `/api/discussions/${discId}/approve`, {
  title: '移动端滚动与键盘联调讨论',
  bg_public: '本讨论用于核对移动端滚动、软键盘与消息历史分页表现。',
  bg_internal: '内部背景：保持测试数据隔离。',
  items: [
    { kind: 'req', ref: createdReqs[0].code },
    { kind: 'req', ref: createdReqs[1].code },
  ],
  sessions: [sessPm, sessDev],
  guests: [],
  shared_invite: true,
})
const discMsgCount = SCALE === 'stress' ? 140 : 48
for (let i = 1; i <= discMsgCount; i++) {
  const withImg = i === discMsgCount - 3 ? [imgChat.id] : []
  const withRef = i === discMsgCount - 1 ? ` 请顺便对照 ${createdReqs[0].code} 的结构化证据。` : ''
  if (i % 2 === 1) {
    await req('POST', `/api/discussions/${discId}/messages`, {
      text: `讨论历史消息 #${i}：用于验证消息流贴底跟随、上翻加载更早历史以及图片加载稳定。${withRef}`,
      files: withImg,
    })
  } else {
    await req(
      'POST',
      `/api/agent/discussions/${discId}/messages`,
      {
        session_key: sessDev,
        text: `开发会话回复 #${i}：已记录视口高度与锚点偏移，支持无跳动恢复。`,
      },
      agentHdr,
    )
  }
}

// 取讨论的访客共用邀请 token
const discDetail = await req('GET', `/api/discussions/${discId}`)
const discInvites = await req('GET', `/api/discussions/${discId}/invites`)
const discGuestToken = discInvites?.shared?.token || ''

// 10. 创建一条凭据（用于「更多 / 管理」页面覆盖）
const secret = await req('POST', '/api/secrets', {
  name: '演示只读令牌',
  purpose: '仅隔离测试使用，非真实密钥',
  days: 7,
  projects: [projA],
  fields: [{ env: 'DEMO_TEST_TOKEN', label: '测试令牌', value: 'demo-placeholder-not-real-0001' }],
})

const manifest = {
  scale: SCALE,
  hub: HUB,
  deviceToken: dev.token,
  projectA: projA,
  projectB: projB,
  spaceId: space.id,
  sessions: { pm: sessPm, dev: sessDev, rev: sessRev, aide: sessAide, beta: sessBeta },
  reqs: {
    total: createdReqs.length,
    first: createdReqs[0].code,
    legacyEvidence: createdReqs[1].code,
    review3: createdReqs[2].code,
    review4: createdReqs[3].code,
    deep17: createdReqs[16].code,
  },
  decisions: {
    approve: decApprove.code,
    choice: decChoice.code,
    points: decPoints.code,
  },
  plan: plan.code,
  discussion: { id: discId, code: discDetail.code, msgCount: discMsgCount, guestToken: discGuestToken },
  shares: {
    publicId: sharePublic.id,
    guestToken,
    pwdId: sharePwd.id,
    guestPwdToken,
    guestPwd: 'guest-pass-456',
  },
  secret: secret.code,
  images: { struct: imgStruct.id, legacy1: imgLegacy1.id, legacy2: imgLegacy2.id, chat: imgChat.id },
}

if (OUT) writeFileSync(OUT, JSON.stringify(manifest, null, 2))
console.log(JSON.stringify(manifest, null, 2))
