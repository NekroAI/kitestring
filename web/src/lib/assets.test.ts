import { test } from 'node:test'
import assert from 'node:assert/strict'
import { sortAssets, parseSort, displayNameOf, titleOf, subIdOf, matchesQuery, assetName, familyId, variantFamily, variantLabel, variantsOf, dirCount, dirTree, inDir, ROOT_DIR, subtypeOf, variantCount, wallSections, batchesOf, metaRows, variantNames, viewGroups, canReview, candidateLabel, comparePair, pendingStatus, recipientOf, reviewDeliveryOpts, stepQueue, coverOf, wallCover, needsAutoThumb, reviewProgress, facetsOf, fileTypeOf, fileTypesOf, fileTagsOf, mediaKindOf, uniqTags, defaultView, detailViews, audioOf, fontOf, isSvg, FONT_SIZES, isDeclared, waveBars, splitWidth, splitWidthCss, SPLIT_MIN, isWideMetaValue, isWideScalarField, partitionSpecRows, filterAssets, fmtSize, fmtTris, glbOf, groupMembers, groupStatus, naturalSort, nextInQueue, overBudget, projectsOf, projectSegments, segmentShown, reviewQueue, wallTiles, type AssetLite, type FileLite, metaView } from './assets.ts'

const png = (name: string): FileLite => ({ id: name, name, mime: 'image/png', size: 1 })
const glb = (name: string): FileLite => ({ id: name, name, mime: 'model/gltf-binary', size: 1 })
let seq = 0
const mk = (x: Partial<AssetLite> & { key: string }): AssetLite => ({
  id: `id${++seq}`,
  code: `A-${seq}`,
  project_id: 'p1',
  batch: 'G11e1',
  kind: 'part',
  category: '车轮',
  status: 'pending',
  version: 1,
  updated_at: '2026-11-19T00:00:00Z',
  ...x,
})

test('项目按最近更新排，同一项目只出现一次', () => {
  const list = [mk({ key: 'a', project_id: 'p1', updated_at: '2026-11-18T00:00:00Z' }), mk({ key: 'b', project_id: 'p2', updated_at: '2026-11-19T00:00:00Z' }), mk({ key: 'c', project_id: 'p1', updated_at: '2026-11-17T00:00:00Z' })]
  assert.deepEqual(projectsOf(list), ['p2', 'p1'])
})

test('批次按自然顺序：G2 在 G11 前，G11e2 在 G11e10 前', () => {
  assert.deepEqual(naturalSort(['G11e10', 'G2', 'G11e2', 'G11d']), ['G2', 'G11d', 'G11e2', 'G11e10'])
})

test('分面只看当前项目，且不受筛选影响；各状态都有计数', () => {
  const list = [mk({ key: 'a', batch: 'G11e2', category: '座椅' }), mk({ key: 'b', batch: 'G11e1', status: 'approved' }), mk({ key: 'c', project_id: 'p2', batch: 'X' })]
  const f = facetsOf(list, 'p1')
  assert.deepEqual(f.batches, ['G11e1', 'G11e2'])
  assert.deepEqual(f.categories, ['车轮', '座椅'].sort(new Intl.Collator('zh', { numeric: true }).compare))
  assert.deepEqual(f.counts, { wip: 0, pending: 1, approved: 1, rework: 0 })
  assert.equal(f.total, 2)
})

test('筛选：项目必选，批次 / 类别 / 状态空串表示全部', () => {
  const list = [mk({ key: 'a', batch: 'G11e2', category: '座椅' }), mk({ key: 'b', status: 'approved' }), mk({ key: 'c', project_id: 'p2' })]
  assert.equal(filterAssets(list, { project: 'p1', batch: '', category: '', status: '' }).length, 2)
  assert.deepEqual(filterAssets(list, { project: 'p1', batch: 'G11e2', category: '', status: '' }).map((a) => a.key), ['a'])
  assert.deepEqual(filterAssets(list, { project: 'p1', batch: '', category: '', status: 'approved' }).map((a) => a.key), ['b'])
})

test('图片墙：同批次同组的候选收成一格，放在第一张的位置；不同批次同名组不合并；落单的照常一格', () => {
  const list = [
    mk({ key: 'cat', kind: 'image', batch: 'G11d' }),
    mk({ key: 'utility_4x4_B', kind: 'image', batch: 'G11d', group: 'utility_4x4' }),
    mk({ key: 'wheel', batch: 'G11d' }),
    mk({ key: 'utility_4x4_A', kind: 'image', batch: 'G11d', group: 'utility_4x4' }),
    mk({ key: 'utility_4x4_A', kind: 'image', batch: 'G11x', group: 'utility_4x4' }),
  ]
  const tiles = wallTiles(list)
  assert.deepEqual(
    tiles.map((t) => (t.type === 'one' ? t.asset.key : `[${t.assets.map((a) => a.key).join(',')}]`)),
    ['cat', '[utility_4x4_A,utility_4x4_B]', 'wheel', 'utility_4x4_A'],
  )
})

test('并排比较取同组全部候选，不受状态筛选影响', () => {
  const list = [mk({ key: 'm_B', batch: 'G11d', group: 'm', status: 'approved' }), mk({ key: 'm_A', batch: 'G11d', group: 'm' }), mk({ key: 'n_A', batch: 'G11d', group: 'n' })]
  assert.deepEqual(groupMembers(list, 'G11d/m').map((a) => a.key), ['m_A', 'm_B'])
})

test('候选的叫法取组名后面的部分', () => {
  assert.equal(candidateLabel({ key: 'utility_4x4_A', group: 'utility_4x4' }), 'A')
  assert.equal(candidateLabel({ key: 'mule-B2', group: 'mule' }), 'B2')
  assert.equal(candidateLabel({ key: 'solo', group: '' }), 'solo')
})

test('一组的状态标记取最需要处理的那个', () => {
  assert.equal(groupStatus([{ status: 'approved' }, { status: 'pending' }]), 'pending')
  assert.equal(groupStatus([{ status: 'approved' }, { status: 'rework' }]), 'rework')
  assert.equal(groupStatus([{ status: 'approved' }, { status: 'approved' }]), 'approved')
})

test('封面：独立的图用它自己；零件优先特写，其次第一张预览；没有图返回 null', () => {
  const v = (x: object) => ({ id: 'v', version: 1, batch: 'b', branch: '', commit: '', created_at: '', ...x })
  assert.equal(coverOf('image', v({ file: png('cat.png') }))?.name, 'cat.png')
  assert.equal(coverOf('part', v({ file: glb('w.glb'), previews: [png('w_hero.png'), png('w_closeup.png')] }))?.name, 'w_closeup.png')
  assert.equal(coverOf('part', v({ file: glb('w.glb'), previews: [png('w_hero.png')] }))?.name, 'w_hero.png')
  assert.equal(coverOf('part', v({ file: glb('w.glb'), previews: [] })), null)
  assert.equal(glbOf('part', v({ file: glb('w.glb') }))?.name, 'w.glb')
  assert.equal(glbOf('image', v({ file: png('cat.png') })), null)
})

test('版本对比：默认最新版和前一版比；看旧版时和它前一版比；看最早一版时和后一版比；只有一版不比', () => {
  const vs = [{ version: 3 }, { version: 2 }, { version: 1 }]
  assert.deepEqual(comparePair(vs), { before: { version: 2 }, after: { version: 3 } })
  assert.deepEqual(comparePair(vs, 2), { before: { version: 1 }, after: { version: 2 } })
  assert.deepEqual(comparePair(vs, 1), { before: { version: 1 }, after: { version: 2 } })
  assert.equal(comparePair([{ version: 1 }]), null)
})

test('尺寸、面数格式', () => {
  assert.equal(fmtSize([0.3, 0.76, 0.76]), '0.300 × 0.760 × 0.760 m')
  assert.equal(fmtSize(null), '')
  assert.equal(fmtTris(1496, 1500), '1496 / 1500')
  assert.equal(fmtTris(982), '982')
  assert.equal(overBudget(1501, 1500), true)
  assert.equal(overBudget(1500, 1500), false)
})

test('审片队列：只取待审，按图片墙顺序，同组候选展开；下一个跳过已审的并从头绕回', () => {
  const list = [mk({ key: 'a', code: 'A-1' }), mk({ key: 'g_A', code: 'A-2', group: 'g' }), mk({ key: 'b', code: 'A-3', status: 'approved' }), mk({ key: 'g_B', code: 'A-4', group: 'g' })]
  const q = reviewQueue(wallTiles(list))
  assert.deepEqual(q, ['A-1', 'A-2', 'A-4'])
  const st: Record<string, string> = { 'A-1': 'pending', 'A-2': 'approved', 'A-4': 'pending' }
  assert.equal(nextInQueue(q, 0, (c) => st[c]), 2)
  assert.equal(nextInQueue(q, 2, (c) => st[c]), 0)
  st['A-1'] = 'rework'
  assert.equal(nextInQueue(q, 2, (c) => st[c]), null)
})

// R-351 第 4 步 & R-700：撤销期里先按审核后的状态显示；wip 可直接通过 / 返工 / 标为待审；返工送达仅认同项目在线活跃提交者或主调度
test('审核：撤销期显示、可下的结论、意见去向、前后切换', () => {
  assert.equal(pendingStatus('pending', 'pass'), 'approved')
  assert.equal(pendingStatus('pending', 'back'), 'rework')
  assert.equal(pendingStatus('wip', 'move', 'pending'), 'pending')
  assert.equal(pendingStatus('pending', undefined), 'pending')
  assert.equal(canReview('pending', 'approved'), true)
  assert.equal(canReview('pending', 'rework'), true)
  assert.equal(canReview('pending', 'pending'), false)
  assert.equal(canReview('approved', 'approved'), false)
  assert.equal(canReview('approved', 'rework'), true)
  assert.equal(canReview('approved', 'pending'), true)
  assert.equal(canReview('rework', 'approved'), true)
  assert.equal(canReview('rework', 'rework'), false)
  assert.equal(canReview('rework', 'pending'), true)
  assert.equal(canReview('wip', 'approved'), true)
  assert.equal(canReview('wip', 'rework'), true)
  assert.equal(canReview('wip', 'pending'), true)
  const sessions = [
    { key: 'claude:a', state: 'parked', title: '美术零件', project_id: 'p1' },
    { key: 'claude:b', state: 'ended', title: '旧会话', project_id: 'p1' },
    { key: 'claude:lost', state: 'lost', title: '失联会话', project_id: 'p1' },
    { key: 'claude:done', state: 'idle', title: '归档会话', project_id: 'p1', done_at: '2026-12-01T00:00:00Z' },
    { key: 'claude:other', state: 'running', title: '别项目会话', project_id: 'p2' },
    { key: 'claude:pm', state: 'parked', role: 'pm', title: '主调度', project_id: 'p1' },
  ]
  assert.deepEqual(recipientOf({ kind: 'session', ref: 'claude:a', name: '推送时的标题' }, sessions, 'p1'), { kind: 'submitter', key: 'claude:a', name: '美术零件' })
  assert.deepEqual(recipientOf({ kind: 'session', ref: 'claude:b' }, sessions, 'p1'), { kind: 'pm', key: 'claude:pm', name: '主调度' })
  assert.deepEqual(recipientOf({ kind: 'session', ref: 'claude:lost' }, sessions, 'p1'), { kind: 'pm', key: 'claude:pm', name: '主调度' })
  assert.deepEqual(recipientOf({ kind: 'session', ref: 'claude:done' }, sessions, 'p1'), { kind: 'pm', key: 'claude:pm', name: '主调度' })
  assert.deepEqual(recipientOf({ kind: 'session', ref: 'claude:other' }, sessions, 'p1'), { kind: 'pm', key: 'claude:pm', name: '主调度' })
  assert.deepEqual(recipientOf({ kind: 'guest', ref: 'g1', name: '小王' }, sessions, 'p1'), { kind: 'pm', key: 'claude:pm', name: '主调度' })
  // 无在线主调度且无活跃提交者 → none
  assert.deepEqual(recipientOf({ kind: 'session', ref: 'claude:lost' }, sessions.filter((s) => s.key !== 'claude:pm'), 'p1'), { kind: 'none' })
  const q = ['A-1', 'A-2', 'A-3']
  assert.equal(stepQueue(q, 'A-2', 1), 'A-3')
  assert.equal(stepQueue(q, 'A-2', -1), 'A-1')
  assert.equal(stepQueue(q, 'A-3', 1), null)
  assert.equal(stepQueue(q, 'A-1', -1), null)
  assert.equal(stepQueue(q, 'A-9', 1), 'A-1')
})

test('送达参数拼装（R-702）：无在线会话时不误传 no_notify，仅用户显式选仅记意见时传 true', () => {
  // 自然无在线会话（auto + noDelivery）：通过和返工都不传 no_notify，以免审核记录被标为主动不送达（sent_as: none）
  assert.deepEqual(
    reviewDeliveryOpts({ verdict: 'approved', target: { mode: 'auto' }, resolved: { noDelivery: true, activeKey: '' }, createReq: false }),
    { target_session: undefined, no_notify: undefined, create_requirement: undefined },
  )
  assert.deepEqual(
    reviewDeliveryOpts({ verdict: 'rework', target: { mode: 'auto' }, resolved: { noDelivery: true, activeKey: '' }, createReq: true }),
    { target_session: undefined, no_notify: undefined, create_requirement: true },
  )
  // 用户显式选择仅记意见（mode: none）：无论通过或返工都传 no_notify: true
  assert.deepEqual(
    reviewDeliveryOpts({ verdict: 'approved', target: { mode: 'none' }, resolved: { noDelivery: true, activeKey: '' }, createReq: false }),
    { target_session: undefined, no_notify: true, create_requirement: undefined },
  )
  assert.deepEqual(
    reviewDeliveryOpts({ verdict: 'rework', target: { mode: 'none' }, resolved: { noDelivery: true, activeKey: '' }, createReq: true }),
    { target_session: undefined, no_notify: true, create_requirement: true },
  )
  // 指定同项目活跃会话：传 target_session，不传 no_notify
  assert.deepEqual(
    reviewDeliveryOpts({ verdict: 'approved', target: { mode: 'session', key: 'claude:dev2' }, resolved: { noDelivery: false, activeKey: 'claude:dev2' }, createReq: false }),
    { target_session: 'claude:dev2', no_notify: undefined, create_requirement: undefined },
  )
  // 标为待审不带任何送达或建草稿参数
  assert.deepEqual(
    reviewDeliveryOpts({ verdict: 'pending', target: { mode: 'none' }, resolved: { noDelivery: true, activeKey: '' }, createReq: true }),
    {},
  )
})

test('按素材 id 推送的素材批次是多值：分面列出全部批次，按任一批次都筛得到；旧条目仍按 batch（R-376）', () => {
  const byId = mk({ key: 'core:weapon.carbine', uid: 'core:weapon.carbine', batch: '', batches: ['G11e1', 'G12'] })
  const old = mk({ key: 'wheel' })
  assert.deepEqual(batchesOf(byId), ['G11e1', 'G12'])
  assert.deepEqual(batchesOf(old), ['G11e1'])
  assert.deepEqual(batchesOf({ batch: '', batches: [] }), [])
  assert.deepEqual(facetsOf([byId, old], 'p1').batches, ['G11e1', 'G12'])
  const f = { project: 'p1', batch: 'G12', category: '', status: '' }
  assert.deepEqual(filterAssets([byId, old], f).map((a) => a.key), ['core:weapon.carbine'])
  assert.equal(filterAssets([byId, old], { ...f, batch: 'G11e1' }).length, 2)
})

test('预览图按机位分组，机位按出现顺序；旧数据没有机位归在一组（R-376）', () => {
  const ps = [{ id: '1', view: 'front' }, { id: '2', view: 'side' }, { id: '3', view: 'front' }, { id: '4' }]
  assert.deepEqual(
    viewGroups(ps).map((g) => [g.view, g.items.map((x) => x.id)]),
    [['front', ['1', '3']], ['side', ['2']], ['', ['4']]],
  )
})

test('项目字段原样展示，通用字段不重复列出（R-376）', () => {
  assert.deepEqual(metaRows({ lod: 2, faction: 'red', rig: { bones: 12 }, id: 'x', triangles: 3, empty: '' }), [
    ['lod', '2'],
    ['faction', 'red'],
    ['rig', '{"bones":12}'],
  ])
  // budget、size 写成对象时（带项目自己的检查项）照样列出，写成数字 / 数组的已在面数、尺寸里
  assert.deepEqual(metaRows({ budget: { triangles: 784, max_surfaces: 2 }, size: [1, 2, 3] }), [['budget', '{"triangles":784,"max_surfaces":2}']])
  assert.deepEqual(variantNames({ default: {}, v2: {} }), ['default', 'v2'])
  assert.deepEqual(variantNames([{ name: 'desert' }, {}]), ['desert'])
  assert.deepEqual(variantNames(null), [])
  assert.deepEqual(metaRows(null), [])
  assert.deepEqual(metaRows([1, 2]), [])
})

test('封面（R-383）：有预览图用预览图；只有 GLB 的零件用自动生成的缩略图并标明；独立的图不需要', () => {
  const glb: FileLite = { id: 'g', name: 'helmet.glb', mime: 'model/gltf-binary', size: 1 }
  const png = (id: string, name = `${id}.png`): FileLite => ({ id, name, mime: 'image/png', size: 1 })
  const v = (o: object) => ({ id: 'v', version: 1, batch: 'G8', branch: '', commit: '', created_at: '', file: glb, ...o })
  assert.deepEqual(wallCover('part', v({ previews: [png('p')] })), { file: png('p'), auto: false })
  assert.equal(wallCover('part', v({ previews: [] })), null)
  assert.deepEqual(wallCover('part', v({ previews: [], auto_thumb: png('t') })), { file: png('t'), auto: true })
  // 有预览图时不用自动缩略图
  assert.equal(wallCover('part', v({ previews: [png('p')], auto_thumb: png('t') }))?.auto, false)
  assert.equal(needsAutoThumb('part', v({ previews: [] })), true)
  assert.equal(needsAutoThumb('part', v({ previews: [], auto_thumb: png('t') })), false)
  assert.equal(needsAutoThumb('part', v({ previews: [png('p')] })), false)
  assert.equal(needsAutoThumb('part', v({ file: null })), false)
  assert.equal(needsAutoThumb('image', v({ file: png('c') })), false)
})

test('审片进度（R-366）：队列里已审的个数（撤销期里按审核后的状态算），通过 / 返工各几个', () => {
  const st: Record<string, string> = { a: 'approved', b: 'pending', c: 'rework', d: 'pending' }
  assert.deepEqual(reviewProgress(['a', 'b', 'c', 'd'], (c) => st[c]), { done: 2, approved: 1, rework: 1 })
  assert.deepEqual(reviewProgress([], (c) => st[c]), { done: 0, approved: 0, rework: 0 })
})

test('文件类型：取扩展名，只按主文件算，预览图不算，可与其他筛选组合（R-388）', () => {
  assert.equal(fileTypeOf({ name: 'a.glb', mime: 'model/gltf-binary' }), 'GLB')
  assert.equal(fileTypeOf({ name: 'a.jpeg', mime: 'image/jpeg' }), 'JPG')
  assert.equal(fileTypeOf({ name: 'noext', mime: 'audio/ogg' }), 'OGG')
  const f = (name: string, mime: string) => ({ id: name, name, mime, size: 1 })
  const mk = (key: string, status: AssetLite['status'], file: ReturnType<typeof f>, previews: ReturnType<typeof f>[] = []): AssetLite =>
    ({ id: key, code: key, project_id: 'p1', batch: 'B1', key, kind: 'part', category: '车轮', status, version: 1, updated_at: '', latest: { id: key, version: 1, batch: 'B1', branch: '', commit: '', file, previews, created_at: '' } })
  const list = [mk('a', 'pending', f('a.glb', 'model/gltf-binary'), [f('a__front.png', 'image/png')]), mk('b', 'approved', f('b.svg', 'image/svg+xml')), mk('c', 'pending', f('c.ttf', 'font/ttf'))]
  assert.deepEqual(fileTypesOf(list[0]), ['GLB'])
  assert.deepEqual(facetsOf(list, 'p1').fileTypes, ['GLB', 'SVG', 'TTF'])
  const base = { project: 'p1', batch: '', category: '', status: '' }
  assert.deepEqual(filterAssets(list, { ...base, ftype: 'PNG' }).map((a) => a.key), [])
  assert.deepEqual(filterAssets(list, { ...base, ftype: 'GLB' }).map((a) => a.key), ['a'])
  assert.deepEqual(filterAssets(list, { ...base, ftype: 'GLB', status: 'approved' }).map((a) => a.key), [])
  assert.deepEqual(filterAssets(list, { ...base, ftype: 'TTF', status: 'pending', category: '车轮', batch: 'B1' }).map((a) => a.key), ['c'])
})

// ---------- 目录层级（R-394） ----------
const idAsset = (uid: string, sub: string, status: AssetLite['status'] = 'approved', variants?: unknown) => {
  const [, rest] = uid.split(':')
  return mk({ key: uid, uid, batch: '', batches: ['G11d'], category: rest.split('.')[0], status, latest: { id: 'v', version: 1, batch: '', branch: '', commit: '', subtype: sub || undefined, variants, created_at: '' } })
}

test('目录树：类别 → 细类带件数和待审 / 返工数，旧条目单独一栏按批次分', () => {
  const list = [
    idAsset('core:concept.cargo_mule', 'vehicle', 'pending'),
    idAsset('core:concept.hats', 'gear', 'rework'),
    idAsset('core:concept.supply_truck', 'vehicle'),
    idAsset('core:vehicle.wheel', ''),
    mk({ key: 'old1', batch: 'G12', status: 'pending' }),
    mk({ key: 'old2', batch: 'G2', status: 'rework' }),
  ]
  const tr = dirTree(list)
  assert.deepEqual(tr.all, { total: 6, pending: 2, rework: 2 })
  assert.deepEqual(tr.cats.map((c) => [c.key, c.total, c.pending, c.rework]), [['concept', 3, 1, 1], ['vehicle', 1, 0, 0]])
  assert.deepEqual(tr.cats[0].children.map((c) => [c.key, c.total]), [['gear', 1], ['vehicle', 2]])
  assert.deepEqual(tr.cats[1].children.map((c) => c.key), [''])
  assert.deepEqual([tr.old.total, tr.old.children.map((c) => c.key)], [2, ['G2', 'G12']])
  assert.deepEqual(dirCount(tr, { ...ROOT_DIR, cat: 'concept', sub: 'vehicle' }), { key: 'vehicle', total: 2, pending: 1, rework: 0, children: [] })
  assert.deepEqual(dirCount(tr, { ...ROOT_DIR, old: true, batch: 'G12' }).total, 1)
  assert.deepEqual(dirCount(tr, { ...ROOT_DIR, cat: 'nope' }).total, 0)
})

test('点一层筛到这一层；旧条目不进类别，类别里没有旧条目', () => {
  const a = idAsset('core:concept.cargo_mule', 'vehicle')
  const old = mk({ key: 'x', batch: 'G12', category: 'concept' })
  assert.equal(inDir(a, ROOT_DIR) && inDir(old, ROOT_DIR), true)
  assert.equal(inDir(a, { ...ROOT_DIR, cat: 'concept' }), true)
  assert.equal(inDir(old, { ...ROOT_DIR, cat: 'concept' }), false)
  assert.equal(inDir(a, { ...ROOT_DIR, cat: 'concept', sub: 'gear' }), false)
  assert.equal(inDir(old, { ...ROOT_DIR, old: true, batch: 'G12' }), true)
  assert.equal(inDir(a, { ...ROOT_DIR, old: true }), false)
})

test('图片墙按下一层分组：全部按类别（旧条目按批次排在后面）、类别按细类（未分细类在最后）、细类不分组', () => {
  const list = [idAsset('core:concept.b', 'vehicle'), idAsset('core:concept.a', ''), idAsset('core:audio.c', 'sound'), mk({ key: 'o', batch: 'G9' })]
  assert.deepEqual(wallSections(list, ROOT_DIR).map((s) => [s.kind, s.key, s.assets.length]), [['cat', 'audio', 1], ['cat', 'concept', 2], ['batch', 'G9', 1]])
  const concept = list.filter((a) => inDir(a, { ...ROOT_DIR, cat: 'concept' }))
  assert.deepEqual(wallSections(concept, { ...ROOT_DIR, cat: 'concept' }).map((s) => [s.kind, s.key]), [['sub', 'vehicle'], ['sub', '']])
  assert.deepEqual(wallSections(concept.slice(1), { ...ROOT_DIR, cat: 'concept' }).map((s) => s.kind), [''])
  assert.deepEqual(wallSections(concept, { ...ROOT_DIR, cat: 'concept', sub: 'vehicle' }).map((s) => s.kind), [''])
  assert.deepEqual(wallSections([list[3]], { ...ROOT_DIR, old: true }).map((s) => [s.kind, s.key]), [['batch', 'G9']])
})

test('素材名去掉命名空间和类别，变体计数只统计实际入库子变体（R-701 不再兜底读原始 JSON）', () => {
  assert.equal(assetName({ uid: 'core:weapon.carbine', key: 'core:weapon.carbine' }), 'carbine')
  assert.equal(assetName({ uid: 'core:ui.icons.reload', key: '' }), 'icons.reload')
  assert.equal(assetName({ uid: '', key: 'wheel_A' }), 'wheel_A')
  // 只有原始 variants JSON 但未拆分入库子变体时，计数应为 0（避免主卡虚标「N 个变体」且点不动）
  assert.equal(variantCount(idAsset('core:concept.a', '', 'approved', { a: {}, b: {}, c: {} })), 0)
  assert.equal(variantCount(idAsset('core:concept.a', '')), 0)
  assert.equal(subtypeOf(idAsset('core:concept.a', 'gear')), 'gear')
})

test('类型标签（R-397）：按文件类型分种类，写成「种类 · 文件类型」用的种类和类型', () => {
  assert.equal(mediaKindOf('GLB'), 'model')
  assert.equal(mediaKindOf('fbx'), 'model')
  assert.equal(mediaKindOf('PNG'), 'image')
  assert.equal(mediaKindOf('JPG'), 'image')
  assert.equal(mediaKindOf('OGG'), 'audio')
  assert.equal(mediaKindOf('MP4'), 'video')
  assert.equal(mediaKindOf('XYZ', 'image/x-foo'), 'image')
  assert.equal(mediaKindOf('TTF', 'font/ttf'), 'font') // R-387 起字体单列一类
  assert.equal(mediaKindOf('ZIP', 'application/zip'), 'other')
  assert.equal(mediaKindOf(''), 'other')
  const f = (name: string, mime: string) => ({ id: name, name, mime, size: 1 })
  const lat = (file: ReturnType<typeof f> | null, previews: ReturnType<typeof f>[] = []) => ({ latest: { id: 'v', version: 1, batch: '', branch: '', commit: '', file, previews, created_at: '' } })
  assert.deepEqual(fileTagsOf(lat(f('a.glb', 'model/gltf-binary'), [f('a__front.png', 'image/png')])), [{ kind: 'model', type: 'GLB' }])
  assert.deepEqual(fileTagsOf(lat(f('b.jpeg', 'image/jpeg'))), [{ kind: 'image', type: 'JPG' }])
  assert.deepEqual(fileTagsOf(lat(null)), [])
  assert.deepEqual(fileTagsOf({ latest: null }), [])
  assert.deepEqual(uniqTags([{ kind: 'image', type: 'PNG' }, { kind: 'model', type: 'GLB' }, { kind: 'image', type: 'PNG' }]), [{ kind: 'image', type: 'PNG' }, { kind: 'model', type: 'GLB' }])
})

test('详情默认视图（R-395）：有 GLB 的零件先看 3D，3D 排在切换的最前；只有图片的照旧看大图', () => {
  const f = (name: string, mime: string) => ({ id: name, name, mime, size: 1 })
  const v = (file: ReturnType<typeof f> | null, previews: ReturnType<typeof f>[] = []) => ({ id: 'v', version: 1, batch: '', branch: '', commit: '', file, previews, created_at: '' })
  assert.equal(defaultView('part', v(f('a.glb', 'model/gltf-binary'), [f('a__front.png', 'image/png')])), 'model')
  assert.equal(defaultView('part', v(f('a.glb', 'model/gltf-binary'))), 'model')
  assert.equal(defaultView('image', v(f('c.png', 'image/png'))), 'image')
  assert.equal(defaultView('part', v(null, [f('a.png', 'image/png')])), 'image')
  assert.equal(defaultView('part', null), 'image')
  assert.deepEqual(detailViews({ glb: true, pair: true, pair3d: true }), ['model', 'image', 'compare', 'compare3d'])
  assert.deepEqual(detailViews({ glb: false, pair: true, pair3d: false }), ['image', 'compare'])
  assert.deepEqual(detailViews({ glb: false, pair: false, pair3d: false }), ['image'])
})

test('宽屏分栏（R-396、R-698）：1920px 起分栏，详情栏宽度 560～1120px（34vw）', () => {
  assert.equal(SPLIT_MIN, 1920)
  assert.equal(splitWidth(1920), 653)
  assert.equal(splitWidth(2560), 870)
  assert.equal(splitWidth(3440), 1120)
  assert.equal(splitWidth(5120), 1120)
  assert.equal(splitWidthCss, 'clamp(560px, 34vw, 1120px)')
})

test('素材详情多列紧凑网格（R-698）：短值入多列，长值 / 链接 / 说明跨整行', () => {
  assert.equal(isWideMetaValue('G12'), false)
  assert.equal(isWideMetaValue('MIT', { preferWide: true }), false)
  assert.equal(isWideMetaValue('CC-BY-4.0 International', { preferWide: true }), true)
  assert.equal(isWideMetaValue('https://example.com/model'), true)
  assert.equal(isWideMetaValue('G1, G2, G3, G4, G5, G6, G7, G8'), true)

  assert.equal(isWideScalarField('lod', '0'), false)
  assert.equal(isWideScalarField('description', '这是一段很长的素材用途和制作细节说明文字'), true)
  assert.equal(isWideScalarField('notes', '第一行\n第二行'), true)
  assert.equal(isWideScalarField('very_long_custom_field_key_name', '1'), true)

  const rows = [
    { k: 'batch', wide: false },
    { k: 'source', wide: true },
    { k: 'category', wide: false },
    { k: 'license', wide: true },
  ]
  assert.deepEqual(
    partitionSpecRows(rows).map((x) => x.k),
    ['batch', 'category', 'source', 'license'],
  )
})

// ---------- 变体与取代（R-380） ----------
test('变体：收进素材本身那一格（审片队列照样逐个过），变体层列出素材本身和全部变体，件数只数素材本身', () => {
  const main = { ...idAsset('core:weapon.carbine', 'rifle', 'approved'), variant: 'default' }
  const ref = { id: main.id, code: main.code, uid: main.uid, key: main.key, status: main.status }
  const v = (name: string, status: AssetLite['status']) => ({ ...idAsset(`core:weapon.carbine@${name}`, 'rifle', status), variant: name, parent: ref })
  const snow = v('snow', 'pending')
  const desert = v('desert', 'rework')
  const other = idAsset('core:weapon.pistol', 'rifle', 'pending')
  const list = [main, snow, desert, other]
  assert.equal(assetName(snow), 'carbine · snow')
  assert.equal(variantLabel(snow), 'snow')
  assert.equal(variantLabel(main), 'default')
  assert.equal(familyId(snow), 'core:weapon.carbine')
  assert.deepEqual(variantsOf(list, main).map((a) => a.variant), ['desert', 'snow'])
  assert.equal(variantCount(main, list), 3)
  const tiles = wallTiles(list)
  assert.deepEqual(tiles.map((x) => (x.type === 'one' ? [x.asset.key, (x.variants ?? []).length] : [])), [['core:weapon.carbine', 2], ['core:weapon.pistol', 0]])
  assert.deepEqual(reviewQueue(tiles), [snow.code, other.code])
  // 按状态筛掉了素材本身：变体单独一格
  assert.deepEqual(wallTiles([snow, other]).map((x) => x.type === 'one' && x.asset.key), ['core:weapon.carbine@snow', 'core:weapon.pistol'])
  // 目录件数只数素材本身，待审 / 返工连变体一起算
  assert.deepEqual(dirTree(list).all, { total: 2, pending: 2, rework: 1 })
  // 变体层
  const d = { ...ROOT_DIR, cat: 'weapon', sub: 'rifle', asset: 'core:weapon.carbine' }
  const here = list.filter((a) => inDir(a, d))
  assert.deepEqual(here.map((a) => a.key), [main.key, snow.key, desert.key])
  assert.deepEqual(wallSections(here, d).map((s) => [s.kind, s.assets.map(variantLabel)]), [['variant', ['default', 'desert', 'snow']]])
  assert.deepEqual(wallTiles(here, false).length, 3)
  assert.deepEqual(dirCount(dirTree(list), d, here), { total: 3, pending: 1, rework: 1 })
  assert.deepEqual(variantFamily(list, 'core:weapon.carbine').map(variantLabel), ['default', 'desert', 'snow'])
})

// R-381：音效素材——先试听，有封面图时才有大图；没有预览图时不用自动缩略图（画波形）；波形按最高一段归一、重采样成固定根数
test('音效：试听视图、封面、波形', () => {
  const ogg: FileLite = { id: 'o', name: 'hit.ogg', mime: 'audio/ogg', size: 1 }
  const v = (previews: FileLite[] = []) => ({ id: 'v', version: 1, batch: '', branch: '', commit: '', file: ogg, previews, audio: { duration_s: 0.5, wave: [0, 10, 20, 40] }, created_at: '' })
  assert.equal(defaultView('audio', v()), 'audio')
  assert.equal(audioOf('audio', v())?.id, 'o')
  assert.equal(audioOf('part', v()), null)
  assert.equal(coverOf('audio', v()), null)
  assert.equal(coverOf('audio', v([png('hit__cover.png')]))?.name, 'hit__cover.png')
  assert.equal(wallCover('audio', v()), null)
  assert.equal(needsAutoThumb('audio', v()), false)
  assert.deepEqual(detailViews({ glb: false, pair: false, pair3d: false, audio: true }), ['audio'])
  assert.deepEqual(detailViews({ glb: false, pair: true, pair3d: false, audio: true, image: true }), ['audio', 'image', 'compare'])
  assert.deepEqual(waveBars([0, 10, 20, 40], 2), [0.25, 1])
  assert.deepEqual(waveBars([0, 40], 4), [0.04, 0.04, 1, 1])
  assert.deepEqual(waveBars(null, 8), [])
  assert.equal(isDeclared({ declared: ['loudness_lufs'] }, 'loudness_lufs'), true)
  assert.equal(isDeclared({}, 'loudness_lufs'), false)
  assert.equal(fileTagsOf({ latest: v() })[0].kind, 'audio')
  assert.deepEqual(metaRows({ audio: { loudness_lufs: -18 }, lod: 2 }), [['lod', '2']])
})

test('字体与 SVG（R-387）：字体先看字形、标签「字体 · TTF」；SVG 是图，当封面用 <img> 显示', () => {
  const f = (name: string, mime: string) => ({ id: name, name, mime, size: 1 })
  const v = (file: ReturnType<typeof f> | null, previews: ReturnType<typeof f>[] = []) => ({ id: 'v', version: 1, batch: '', branch: '', commit: '', file, previews, created_at: '' })
  const ttf = v(f('mono.ttf', 'font/ttf'))
  assert.equal(defaultView('font', ttf), 'font')
  assert.equal(fontOf('font', ttf)?.name, 'mono.ttf')
  assert.equal(fontOf('image', ttf), null)
  assert.equal(coverOf('font', ttf), null)
  assert.deepEqual(detailViews({ glb: false, pair: false, pair3d: false, font: true }), ['font'])
  assert.deepEqual(detailViews({ glb: false, pair: false, pair3d: false, font: true, image: true }), ['font', 'image'])
  assert.deepEqual(fileTagsOf({ latest: ttf }), [{ kind: 'font', type: 'TTF' }])
  assert.equal(mediaKindOf('WOFF2'), 'font')
  assert.equal(mediaKindOf('', 'font/otf'), 'font')
  const svg = v(f('icon.svg', 'image/svg+xml'))
  assert.equal(isSvg(svg.file), true)
  assert.equal(isSvg(f('a.png', 'image/png')), false)
  assert.equal(coverOf('image', svg)?.name, 'icon.svg')
  assert.equal(wallCover('image', svg)?.auto, false)
  assert.equal(defaultView('image', svg), 'image')
  assert.deepEqual(fileTagsOf({ latest: svg }), [{ kind: 'image', type: 'SVG' }])
  assert.ok(FONT_SIZES.length >= 3 && FONT_SIZES[0] < FONT_SIZES[FONT_SIZES.length - 1])
})

test('中文名（R-400）：有时作主标题、id 作副标题，变体沿用，没有时照旧；搜索按 id 或中文名', () => {
  const named = mk({ key: 'core:weapon.carbine', uid: 'core:weapon.carbine', latest: { id: 'v', version: 1, batch: '', branch: '', commit: '', created_at: '', name: '卡宾枪' } })
  const plain = mk({ key: 'core:weapon.pistol', uid: 'core:weapon.pistol' })
  assert.equal(titleOf(named), '卡宾枪')
  assert.equal(subIdOf(named), 'core:weapon.carbine')
  assert.equal(titleOf(plain), 'pistol')
  assert.equal(subIdOf(plain), '')
  assert.equal(displayNameOf(plain), '')
  const v = { ...named, uid: 'core:weapon.carbine@desert', key: 'core:weapon.carbine@desert', variant: 'desert', parent: { id: 'x', code: 'A-1', uid: 'core:weapon.carbine', key: 'core:weapon.carbine', status: 'pending' as const } }
  assert.equal(titleOf(v), '卡宾枪 · desert')
  assert.ok(matchesQuery(named, '卡宾') && matchesQuery(named, 'CARBINE') && !matchesQuery(plain, '卡宾') && matchesQuery(plain, ''))
  assert.deepEqual(filterAssets([named, plain], { project: named.project_id, batch: '', category: '', status: '', q: ' 卡宾枪 ' }), [named])
})

test('metaView（R-401）：对象数组成表格、对象成两列表、短列表一行、原始数据保留整份', () => {
  const m = { lod: 2, materials: ['a', 'b'], id: 'x', nodes: [{ name: 'A', loc: [1, 2, 3] }, { name: 'B', role: 'r' }], budget: { triangles: 784 } }
  const v = metaView(m)
  assert.deepEqual(v.scalars, [['lod', '2'], ['materials', 'a、b']])
  assert.deepEqual(v.tables[0], { key: 'nodes', columns: ['name', 'loc', 'role'], rows: [['A', '1, 2, 3', ''], ['B', '', 'r']], cut: false })
  assert.deepEqual(v.tables[1], { key: 'budget', columns: [], rows: [['triangles', '784']], cut: false })
  assert.equal(JSON.parse(v.raw).id, 'x')
  const wide = metaView({ t: [Object.fromEntries(Array.from({ length: 10 }, (_, i) => ['c' + i, i]))] })
  assert.equal(wide.tables[0].columns.length, 8)
  assert.equal(wide.tables[0].cut, true)
  assert.deepEqual(metaView(null), { scalars: [], tables: [], raw: '' })
})

// R-410：排序。最近更新看最新版本的推送时间（latest.created_at），变体的新版本算到素材本身，只改状态（updated_at）不算。
const pushed = (uid: string, at: string, over: Partial<AssetLite> = {}) => {
  const a = idAsset(uid, '')
  return { ...a, latest: { ...a.latest!, created_at: at }, ...over }
}

test('排序：最近更新在前，变体新版本算素材本身，改状态不算；名称自然排序；推送先后按编号', () => {
  const a10 = pushed('core:w.a10', '2026-11-20T01:00:00Z')
  const a2 = pushed('core:w.a2', '2026-11-20T00:10:00Z', { updated_at: '2026-11-30T00:00:00Z' })
  const b = pushed('core:w.b', '2026-11-20T00:30:00Z')
  b.latest!.name = '卡宾枪'
  const bv = pushed('core:w.b', '2026-11-20T02:00:00Z', { parent: { id: b.id, code: b.code, key: b.key, status: 'approved' }, variant: 'desert' })
  const list = [a10, a2, b, bv]
  const ids = (xs: AssetLite[]) => xs.map((x) => x.code)
  assert.deepEqual(ids(sortAssets(list, 'recent')), [bv.code, b.code, a10.code, a2.code])
  assert.deepEqual(ids(sortAssets(list, 'seq')), [a10.code, a2.code, b.code, bv.code])
  const byName = ids(sortAssets(list, 'name'))
  assert.ok(byName.indexOf(a2.code) < byName.indexOf(a10.code)) // a2 在 a10 前（自然排序）
  assert.equal(parseSort('x'), 'recent')
  assert.equal(parseSort('seq'), 'seq')
})

test('排序：最近更新时组之间按组里最新一件排，其他排序下组按名字排', () => {
  const list = [pushed('core:audio.c', '2026-11-20T01:00:00Z'), pushed('core:concept.a', '2026-11-20T03:00:00Z'), pushed('core:concept.b', '2026-11-20T00:00:00Z')]
  assert.deepEqual(wallSections(list, ROOT_DIR, 'recent').map((s) => s.key), ['concept', 'audio'])
  assert.deepEqual(wallSections(list, ROOT_DIR, 'recent')[0].assets.map((x) => x.key), ['core:concept.a', 'core:concept.b'])
  assert.deepEqual(wallSections(list, ROOT_DIR, 'name').map((s) => s.key), ['audio', 'concept'])
  assert.deepEqual(wallSections(list, ROOT_DIR, 'seq')[1].assets.map((x) => x.key), ['core:concept.a', 'core:concept.b'])
})

// ---------- 类别中文名（R-411） ----------
test('类别中文名：目录树带名字并按显示名排，没写的照旧；搜索、分组标题同样', () => {
  const list = [idAsset('core:prop.a', 'crate'), idAsset('core:prop.b', 'box'), idAsset('core:vehicle.c', 'car'), idAsset('core:audio.d', '')]
  const names = { prop: { name: '道具', subtypes: { crate: '箱子' } }, vehicle: {} }
  const tr = dirTree(list, names)
  const prop = tr.cats.find((c) => c.key === 'prop')!
  assert.equal(prop.name, '道具')
  assert.equal(tr.cats.find((c) => c.key === 'vehicle')!.name, undefined)
  assert.deepEqual(prop.children.map((s) => [s.key, s.name]), [['crate', '箱子'], ['box', undefined]])
  assert.deepEqual(dirTree(list).cats.map((c) => c.key), ['audio', 'prop', 'vehicle'])
  const secs = wallSections(list, ROOT_DIR, undefined, names)
  assert.deepEqual(secs.map((s) => s.key), tr.cats.map((c) => c.key))
  assert.equal(secs.find((s) => s.key === 'prop')!.name, '道具')
  const sub = wallSections(list.filter((a) => a.category === 'prop'), { ...ROOT_DIR, cat: 'prop' }, undefined, names)
  assert.deepEqual(sub.map((s) => [s.key, s.name]), [['crate', '箱子'], ['box', undefined]])
  const a = list[0]
  assert.ok(matchesQuery(a, '道具', names) && matchesQuery(a, '箱子', names))
  assert.ok(!matchesQuery(list[2], '道具', names) && !matchesQuery(a, '道具'))
})

test('按项目分段：按给定项目顺序，范围外和没有素材的项目不出段，不在顺序里的排在后面（R-510）', () => {
  const list = [
    mk({ key: 'a', project_id: 'p1', status: 'pending' }),
    mk({ key: 'b', project_id: 'p2', status: 'approved' }),
    mk({ key: 'c', project_id: 'p3', status: 'rework' }),
    mk({ key: 'd', project_id: 'p4', updated_at: '2026-11-20T00:00:00Z' }),
    mk({ key: 'e', project_id: 'p1', status: 'rework' }),
  ]
  const segs = projectSegments(list, ['p2', 'p9', 'p1'], (p) => p !== 'p3')
  assert.deepEqual(
    segs.map((s) => s.project),
    ['p2', 'p1', 'p4'],
  )
  assert.deepEqual(segs[1].count, { total: 2, pending: 1, rework: 1 })
})

test('按项目分段：变体不另算一件，待审、返工连变体一起算（R-510）', () => {
  const list = [mk({ key: 'x', uid: 'core:a.x', project_id: 'p1', status: 'approved' }), mk({ key: 'x@d', uid: 'core:a.x@d', project_id: 'p1', status: 'pending', parent: { id: 'idx', code: 'A-1', uid: 'core:a.x', key: 'x', status: 'approved' } })]
  assert.deepEqual(projectSegments(list, ['p1'], () => true)[0].count, { total: 1, pending: 1, rework: 0 })
})

test('分段筛选后没有素材就不显示，没筛选时照常显示（R-510）', () => {
  assert.equal(segmentShown(0, true), false)
  assert.equal(segmentShown(0, false), true)
  assert.equal(segmentShown(3, true), true)
})

// R-586：文档素材——id 是「命名空间:相对路径」，正文里的相对链接、相对图片按这篇的路径解析
test('文档的相对链接和图片', async () => {
  const { resolveDocRef, docImage, headingSlug, docOf } = await import('./assets.ts')
  const from = 'lore:势力/北境.md'
  assert.deepEqual(resolveDocRef(from, '../races/elf.md'), { uid: 'lore:races/elf.md', hash: '' })
  assert.deepEqual(resolveDocRef(from, '南境.md#历史'), { uid: 'lore:势力/南境.md', hash: '历史' })
  assert.deepEqual(resolveDocRef(from, './%E5%8D%97%E5%A2%83.md'), { uid: 'lore:势力/南境.md', hash: '' })
  assert.deepEqual(resolveDocRef(from, '#气候'), { uid: from, hash: '气候' })
  assert.deepEqual(resolveDocRef(from, '../../x.md'), { uid: '', hash: '' }) // 跑出推送目录
  assert.equal(resolveDocRef(from, 'https://example.com/a.md'), null)
  assert.equal(resolveDocRef(from, 'mailto:a@example.com'), null)
  assert.equal(resolveDocRef(from, '/abs.md'), null)
  const map = { id: 'm', name: 'map.png', mime: 'image/png', size: 1, view: '势力/img/map.png' }
  assert.equal(docImage(from, 'img/map.png', [map]), map)
  assert.equal(docImage(from, 'img/other.png', [map]), null)
  assert.equal(docImage(from, 'https://example.com/a.png', [map]), null)
  assert.equal(headingSlug('Hello World! 北境 历史'), 'hello-world-北境-历史')
  const md = { id: 'd', name: 'a.md', mime: 'text/markdown', size: 1 }
  const v = { id: 'v', version: 1, batch: '', branch: '', commit: '', created_at: '', file: md, previews: [map] }
  assert.equal(docOf('doc', v), md)
  assert.equal(docOf('image', v), null)
  assert.equal(coverOf('doc', v), null) // 正文里的图不当封面
  assert.equal(defaultView('doc', v), 'doc')
  assert.deepEqual(detailViews({ glb: false, pair: false, pair3d: false, doc: true }), ['doc'])
  assert.equal(mediaKindOf('MD', 'text/markdown'), 'doc')
  assert.equal(mediaKindOf('PDF', 'application/pdf'), 'doc')
})

// R-701：display.name 优先、为空兜底 meta.title；类别 / 细类中文名映射；全 superseded 隐藏「按批次（旧）」；统一兄弟变体切换；3D 默认对比与 auto_thumb 回退。
test('R-701 中文名兜底 meta.title 与类别中文名显示', async () => {
  const { detailTitleOf, rawDisplayNameOf, catLabelOf, variantNoteOf } = await import('./assets.ts')
  const fallback = mk({
    key: 'core:vehicle.drone_c2',
    uid: 'core:vehicle.drone_c2',
    category: 'vehicle',
    latest: { id: 'v', version: 1, batch: '', branch: '', commit: '', created_at: '', subtype: 'drone', meta: { title: 'C-2 货运无人机' } },
  })
  const preferDisplay = mk({
    key: 'core:vehicle.drone_c2',
    uid: 'core:vehicle.drone_c2',
    category: 'vehicle',
    latest: { id: 'v', version: 1, batch: '', branch: '', commit: '', created_at: '', name: '货运无人机（新）', meta: { title: '旧标题' } },
  })
  assert.equal(rawDisplayNameOf(fallback.latest), 'C-2 货运无人机')
  assert.equal(displayNameOf(fallback), 'C-2 货运无人机')
  assert.equal(titleOf(fallback), 'C-2 货运无人机')
  assert.equal(detailTitleOf(fallback), 'C-2 货运无人机')
  assert.equal(subIdOf(fallback), 'core:vehicle.drone_c2')
  assert.equal(matchesQuery(fallback, '货运无人机'), true)
  assert.equal(titleOf(preferDisplay), '货运无人机（新）')
  // 子变体带独立 label 与 note
  const child = mk({
    key: 'core:vehicle.drone_c2@desert',
    uid: 'core:vehicle.drone_c2@desert',
    variant: 'desert',
    parent: { id: fallback.id, code: fallback.code, uid: fallback.uid, key: fallback.key, status: 'approved' },
    latest: { id: 'v2', version: 1, batch: '', branch: '', commit: '', created_at: '', variant_label: '沙漠涂装', variant_note: '沙色防尘涂装', meta: { title: 'C-2 货运无人机' } },
  })
  assert.equal(titleOf(child), 'C-2 货运无人机 · 沙漠涂装')
  assert.equal(detailTitleOf(child), 'C-2 货运无人机 · 沙漠涂装')
  assert.equal(variantLabel(child), '沙漠涂装')
  assert.equal(variantNoteOf(child), '沙色防尘涂装')
  assert.equal(matchesQuery(child, '防尘'), true)
  // 类别 / 细类中文名映射
  const names = { vehicle: { name: '载具', subtypes: { drone: '无人机' } } }
  assert.equal(catLabelOf(names, fallback), '无人机')
  assert.equal(catLabelOf(names, { ...fallback, latest: { ...fallback.latest!, subtype: '' } }), '载具')
  assert.equal(catLabelOf(undefined, fallback), 'drone')
})

test('R-701 旧按批次全部被取代或无有效旧条目时自动隐藏「按批次（旧）」', async () => {
  const { hasActiveLegacy } = await import('./assets.ts')
  const modern = idAsset('core:vehicle.drone_c2', 'drone')
  const oldSuperseded = mk({
    key: 'drone_old',
    batch: 'G1',
    superseded_by: { id: modern.id, code: modern.code, uid: modern.uid, key: modern.key, status: 'approved' },
  })
  const oldActive = mk({ key: 'crate_old', batch: 'G1' })
  // 1. 无旧条目
  assert.equal(dirTree([modern]).oldActive, 0)
  assert.equal(hasActiveLegacy([modern]), false)
  // 2. 全部旧条目均已被取代
  assert.equal(dirTree([modern, oldSuperseded]).oldActive, 0)
  assert.equal(hasActiveLegacy([modern, oldSuperseded]), false)
  // 3. 仍有未取代的有效旧条目
  assert.equal(dirTree([modern, oldSuperseded, oldActive]).oldActive, 1)
  assert.equal(hasActiveLegacy([modern, oldSuperseded, oldActive]), true)
})

test('R-701 主素材与任意子变体详情返回同一条完整的兄弟变体切换列表', async () => {
  const { detailVariantFamily } = await import('./assets.ts')
  const mainRef = { id: 'm1', code: 'A-10', uid: 'core:v.drone', key: 'core:v.drone', variant: 'default', variant_label: '标准涂装', variant_note: '默认货舱', status: 'approved' as const }
  const desertRef = { id: 'c1', code: 'A-11', uid: 'core:v.drone@desert', key: 'core:v.drone@desert', variant: 'desert', variant_label: '沙漠涂装', variant_note: '沙色迷彩', status: 'pending' as const }
  const snowRef = { id: 'c2', code: 'A-12', uid: 'core:v.drone@snow', key: 'core:v.drone@snow', variant: 'snow', variant_label: '雪地涂装', variant_note: '防冻机身', status: 'rework' as const }

  const fromMain = detailVariantFamily({
    id: 'm1', code: 'A-10', uid: 'core:v.drone', key: 'core:v.drone', variant: 'default', status: 'approved',
    latest: { variant_label: '标准涂装', variant_note: '默认货舱' },
    variants: [snowRef, desertRef],
  })
  const fromChild = detailVariantFamily({
    id: 'c1', code: 'A-11', uid: 'core:v.drone@desert', key: 'core:v.drone@desert', variant: 'desert', status: 'pending',
    latest: { variant_label: '沙漠涂装', variant_note: '沙色迷彩' },
    parent: mainRef,
    siblings: [snowRef, desertRef],
  })
  assert.equal(fromMain?.familyUid, 'core:v.drone')
  assert.equal(fromChild?.familyUid, 'core:v.drone')
  assert.deepEqual(fromMain?.items.map((x) => [x.code, x.label, x.note, x.isDefault, x.current]), [
    ['A-10', '标准涂装', '默认货舱', true, true],
    ['A-11', '沙漠涂装', '沙色迷彩', false, false],
    ['A-12', '雪地涂装', '防冻机身', false, false],
  ])
  assert.deepEqual(fromChild?.items.map((x) => [x.code, x.label, x.note, x.isDefault, x.current]), [
    ['A-10', '标准涂装', '默认货舱', true, false],
    ['A-11', '沙漠涂装', '沙色迷彩', false, true],
    ['A-12', '雪地涂装', '防冻机身', false, false],
  ])
})

test('R-701 比较视图：3D 素材默认进 3D 对比，图片模式回退 auto_thumb，相机同步通知兄弟视口', async () => {
  const { defaultCompareMode, compareCoverOf } = await import('./assets.ts')
  const { createCamSync } = await import('./camSync.ts')
  const glbFile = { id: 'g1', name: 'm.glb', mime: 'model/gltf-binary', size: 10 }
  const thumb = { id: 't1', name: 'auto.png', mime: 'image/png', size: 10 }
  const partWithAuto = mk({ kind: 'part', latest: { id: 'v1', version: 1, batch: '', branch: '', commit: '', created_at: '', file: glbFile, previews: [], auto_thumb: thumb } })
  const partWithPreview = mk({ kind: 'part', latest: { id: 'v2', version: 1, batch: '', branch: '', commit: '', created_at: '', file: glbFile, previews: [png('m__front.png')], auto_thumb: thumb } })
  const imgAsset = mk({ kind: 'image', latest: { id: 'v3', version: 1, batch: '', branch: '', commit: '', created_at: '', file: png('a.png') } })

  assert.equal(defaultCompareMode([partWithAuto, partWithPreview]), 'model')
  assert.equal(defaultCompareMode([partWithAuto, imgAsset]), 'image')
  assert.equal(defaultCompareMode([imgAsset, imgAsset]), 'image')
  assert.deepEqual(compareCoverOf(partWithAuto), { file: thumb, auto: true })
  assert.deepEqual(compareCoverOf(partWithPreview), { file: png('m__front.png'), auto: false })

  // 相机同步：广播给订阅者并保留最新姿态
  const cs = createCamSync()
  const got: string[] = []
  const unsub = cs.subscribe((pose, from) => got.push(`${from}:${pose.zoom}`))
  cs.publish('v1', { dir: [0, 0, 1], zoom: 1.5, pan: [0, 0, 0] })
  assert.deepEqual(got, ['v1:1.5'])
  assert.equal(cs.latest()?.zoom, 1.5)
  unsub()
  cs.publish('v2', { dir: [1, 0, 0], zoom: 2, pan: [0, 0, 0] })
  assert.deepEqual(got, ['v1:1.5'])
})
