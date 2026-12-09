import { test } from 'node:test'
import assert from 'node:assert/strict'
import { activateRefEvent, assetRefTitle, assetToRefInfo, discussRefPattern, refKind, refPattern, shortTitle } from './refmark.ts'

test('refPattern 识别全站 R/P/D/S/A 编号且不误伤子编号或拼接词', () => {
  const sample = '请核对 A-12、R-699（参考 P-5、D-13871 与 S-3），忽略 A-12-B、fooA-9、A-9bar、_A-8、A-8_。'
  const matches = [...sample.matchAll(refPattern)].map((m) => m[1])
  assert.deepEqual(matches, ['A-12', 'R-699', 'P-5', 'D-13871', 'S-3'])

  const parts = '查看A-42模型和A-7纹理'.split(refPattern)
  assert.deepEqual(parts, ['查看', 'A-42', '模型和', 'A-7', '纹理'])
})

test('discussRefPattern 保持仅匹配 R/P/A 编号', () => {
  const matches = [...'A-1 R-2 P-3 D-4 S-5'.matchAll(discussRefPattern)].map((m) => m[1])
  assert.deepEqual(matches, ['A-1', 'R-2', 'P-3'])
})

test('refKind 正确识别 A-x 与其他类型编号', () => {
  assert.equal(refKind('A-1'), 'asset')
  assert.equal(refKind('A-999'), 'asset')
  assert.equal(refKind('R-699'), 'req')
  assert.equal(refKind('P-12'), 'plan')
  assert.equal(refKind('D-13871'), 'dec')
  assert.equal(refKind('S-4'), 'secret')
  assert.equal(refKind('X-1'), null)
})

test('assetRefTitle 兼容 display.name、meta.title、变体与去命名空间短名', () => {
  // 1. display.name（映射在 latest.name）优先
  assert.equal(
    assetRefTitle({
      code: 'A-1',
      uid: 'core:weapon.carbine',
      key: 'core:weapon.carbine',
      kind: 'part',
      status: 'pending',
      project_id: 'p1',
      latest: { name: '标准卡宾枪', meta: { title: 'Meta 标题' } },
    }),
    '标准卡宾枪',
  )

  // 2. 变体拼接变体名
  assert.equal(
    assetRefTitle({
      code: 'A-2',
      uid: 'core:weapon.carbine@desert',
      key: 'core:weapon.carbine@desert',
      kind: 'part',
      status: 'approved',
      project_id: 'p1',
      variant: 'desert',
      parent: { id: '1', code: 'A-1', uid: 'core:weapon.carbine', key: 'core:weapon.carbine', status: 'pending' },
      latest: { name: '标准卡宾枪' },
    }),
    '标准卡宾枪 · desert',
  )

  // 3. 无 latest.name 时兼容 meta.title
  assert.equal(
    assetRefTitle({
      code: 'A-3',
      uid: 'core:prop.crate',
      key: 'core:prop.crate',
      kind: 'part',
      status: 'wip',
      project_id: 'p1',
      latest: { meta: { title: '军用补给箱' } },
    }),
    '军用补给箱',
  )

  // 4. 兼容 meta.display.name
  assert.equal(
    assetRefTitle({
      code: 'A-4',
      uid: 'core:prop.barrel',
      key: 'core:prop.barrel',
      kind: 'part',
      status: 'wip',
      project_id: 'p1',
      latest: { meta: { display: { name: '金属油桶' } } },
    }),
    '金属油桶',
  )

  // 5. 兜底为去掉命名空间与类别前缀的短名（避免 shortTitle 被冒号截成命名空间）
  const fallback = assetRefTitle({
    code: 'A-5',
    uid: 'core:weapon.carbine',
    key: 'core:weapon.carbine',
    kind: 'part',
    status: 'rework',
    project_id: 'p1',
  })
  assert.equal(fallback, 'carbine')
  assert.equal(shortTitle(fallback), 'carbine')
})

test('assetToRefInfo 生成完整素材印记信息（含文档标记与项目）', () => {
  const docInfo = assetToRefInfo(
    {
      code: 'A-88',
      uid: 'core:doc.combat',
      key: 'core:doc.combat',
      kind: 'doc',
      status: 'approved',
      project_id: 'proj-1',
      latest: { name: '战斗数值规范' },
    },
    '星火项目',
  )
  assert.deepEqual(docInfo, {
    kind: 'asset',
    code: 'A-88',
    title: '战斗数值规范',
    status: 'approved',
    turn: false,
    project: '星火项目',
    projectId: 'proj-1',
    doc: true,
  })

  const partInfo = assetToRefInfo({
    code: 'A-89',
    uid: 'core:char.hero',
    key: 'core:char.hero',
    kind: 'part',
    status: 'pending',
    project_id: 'proj-1',
    latest: { name: '主角素体' },
  })
  assert.equal(partInfo.doc, false)
  assert.equal(partInfo.project, undefined)
  assert.equal(partInfo.projectId, 'proj-1')
})

test('activateRefEvent 阻止冒泡与默认行为，避免嵌入选项内误选', () => {
  let stopped = false
  let prevented = false
  let parentPicked = false
  const opened: string[] = []

  const ev = {
    stopPropagation: () => {
      stopped = true
    },
    preventDefault: () => {
      prevented = true
    },
  }

  activateRefEvent(ev, (code) => opened.push(code), 'A-12')
  // 模拟父级 radio / checkbox 仅在未阻止冒泡时触发
  if (!stopped) parentPicked = true

  assert.equal(stopped, true)
  assert.equal(prevented, true)
  assert.equal(parentPicked, false)
  assert.deepEqual(opened, ['A-12'])
})
