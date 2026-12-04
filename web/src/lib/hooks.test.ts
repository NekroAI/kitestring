import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  draftNotes,
  effectiveLevels,
  eventQuery,
  filterActive,
  firstMatch,
  groupByProject,
  levelOptions,
  levelTier,
  moveRule,
  rangeSince,
  ruleEffective,
  ruleLevel,
  ruleMatches,
  sameRules,
  urlPartial,
  shadowedBy,
  sortRules,
  toRuleIn,
  toggleAction,
  type RuleLike,
  type TypeLike,
} from './hooks.ts'

const types: TypeLike[] = [
  { name: 'crash', levels: ['严重', '警告', '提示'] },
  { name: 'feedback' }, // 未声明级别 → 默认三档
  { name: 'job', levels: ['P0', 'P1', 'P2', 'P3'] },
]
const rule = (x: Partial<RuleLike>): RuleLike => ({ event_type: '*', actions: ['archive'], ...x })

test('未声明级别时用默认三档', () => {
  assert.deepEqual(effectiveLevels({ name: 'x' }), ['严重', '警告', '提示'])
  assert.deepEqual(effectiveLevels({ name: 'x', levels: [] }), ['严重', '警告', '提示'])
  assert.deepEqual(effectiveLevels(types[2]), ['P0', 'P1', 'P2', 'P3'])
})

test('级别按序号取颜色深浅：最高最深、最低最浅', () => {
  assert.deepEqual([0, 1, 2].map((i) => levelTier(i, 3)), [0, 1, 3])
  assert.deepEqual([0, 1, 2, 3].map((i) => levelTier(i, 4)), [0, 1, 2, 3])
  assert.deepEqual([0, 1].map((i) => levelTier(i, 2)), [0, 3])
  assert.equal(levelTier(0, 1), 1)
  assert.equal(levelTier(-1, 3), 1, '未声明的级别取中间档')
})

test('规则的级别写法：全部 / 某级 / 某级及以上', () => {
  assert.deepEqual(ruleLevel({}), { kind: 'all' })
  assert.deepEqual(ruleLevel({ level: '*', level_gte: true }), { kind: 'all' })
  assert.deepEqual(ruleLevel({ level: '警告' }), { kind: 'one', level: '警告' })
  assert.deepEqual(ruleLevel({ level: 'P1', level_gte: true }), { kind: 'gte', level: 'P1' })
})

test('某级及以上按申请方声明的顺序匹配', () => {
  const r = rule({ event_type: 'job', level: 'P1', level_gte: true })
  assert.equal(ruleMatches(r, { event_type: 'job', level: 'P0' }, types), true)
  assert.equal(ruleMatches(r, { event_type: 'job', level: 'P1' }, types), true)
  assert.equal(ruleMatches(r, { event_type: 'job', level: 'P2' }, types), false)
  assert.equal(ruleMatches(r, { event_type: 'crash', level: '严重' }, types), false, '类型不同不命中')
  const one = rule({ event_type: '*', level: '警告' })
  assert.equal(ruleMatches(one, { event_type: 'feedback', level: '警告' }, types), true)
  assert.equal(ruleMatches(one, { event_type: 'feedback', level: '严重' }, types), false)
  assert.equal(ruleMatches(rule({}), { event_type: 'unknown', level: '严重' }, types), false, '未声明的类型不命中')
})

test('按顺序命中第一条；待批准、被拒的唤醒规则视为不存在', () => {
  const rules = [
    rule({ event_type: 'crash', level: '严重', actions: ['wake_pm'], has_wake: true, approval_state: 'pending' }),
    rule({ event_type: 'crash', level: '严重', actions: ['wake_aide'], has_wake: true, approval_state: 'rejected' }),
    rule({ event_type: 'crash', level: '警告', level_gte: true, actions: ['wake_pm'], has_wake: true, approval_state: 'approved' }),
    rule({ event_type: 'crash' }),
  ]
  assert.equal(firstMatch(rules, { event_type: 'crash', level: '严重' }, types), 2)
  assert.equal(firstMatch(rules, { event_type: 'crash', level: '提示' }, types), 3)
  assert.equal(firstMatch(rules, { event_type: 'feedback', level: '严重' }, types), -1, '都不命中走其余事件：只存档')
  assert.equal(ruleEffective(rules[0]), false)
  assert.equal(ruleEffective(rule({ actions: ['archive'] })), true)
})

test('前面的生效规则完全覆盖时，后面的规则标为不会命中', () => {
  const rules = [
    rule({ event_type: 'crash', level: '警告', level_gte: true, actions: ['wake_pm'], has_wake: true, approval_state: 'approved' }),
    rule({ event_type: 'crash', level: '严重' }),
    rule({ event_type: 'crash' }),
    rule({ event_type: '*', level: '提示' }),
  ]
  assert.equal(shadowedBy(rules, 1, types), 0, '严重已被「警告及以上」拿走')
  assert.equal(shadowedBy(rules, 2, types), -1, '提示还会落到这条')
  assert.equal(shadowedBy(rules, 3, types), -1, '其它类型的提示还会落到这条')
  const pending = [rule({ event_type: 'crash', actions: ['wake_pm'], has_wake: true, approval_state: 'pending' }), rule({ event_type: 'crash' })]
  assert.equal(shadowedBy(pending, 1, types), -1, '待批准的规则不算覆盖')
  const all = [rule({}), rule({ event_type: 'job', level: 'P0' })]
  assert.equal(shadowedBy(all, 1, types), 0)
})

test('规则排序与上下移动', () => {
  const list = sortRules([{ sort_order: 3, id: 'c' }, { sort_order: 1, id: 'a' }, { sort_order: 2, id: 'b' }]).map((x) => x.id)
  assert.deepEqual(list, ['a', 'b', 'c'])
  assert.deepEqual(moveRule(list, 2, -1), ['a', 'c', 'b'])
  assert.deepEqual(moveRule(list, 0, 1), ['b', 'a', 'c'])
  assert.equal(moveRule(list, 0, -1), list, '越界不动')
  assert.equal(moveRule(list, 2, 1), list)
})

test('动作：只存档与唤醒互斥，唤醒全取消回到只存档', () => {
  assert.deepEqual(toggleAction(['archive'], 'wake_pm'), ['wake_pm'])
  assert.deepEqual(toggleAction(['wake_pm'], 'wake_wait'), ['wake_pm', 'wake_wait'])
  assert.deepEqual(toggleAction(['wake_wait'], 'wake_pm'), ['wake_pm', 'wake_wait'], '按固定顺序排列')
  assert.deepEqual(toggleAction(['wake_pm'], 'wake_pm'), ['archive'])
  assert.deepEqual(toggleAction(['wake_pm', 'wake_aide'], 'archive'), ['archive'])
})

test('提交的规则格式与改动判断', () => {
  assert.deepEqual(toRuleIn(rule({ level: '*', level_gte: true, actions: [] })), { event_type: '*', level: '', level_gte: false, actions: ['archive'] })
  const a = [rule({ event_type: 'crash', level: '严重', actions: ['wake_pm'] })]
  assert.equal(sameRules(a, [rule({ event_type: 'crash', level: '严重', actions: ['wake_pm'] })]), true)
  assert.equal(sameRules(a, [rule({ event_type: 'crash', level: '严重', level_gte: true, actions: ['wake_pm'] })]), false)
})

test('级别筛选选项：先列某级及以上，再列各级，同名去重', () => {
  const opts = levelOptions(types.slice(0, 2)).map((o) => `${o.level}${o.gte ? '+' : ''}`)
  assert.deepEqual(opts, ['严重+', '警告+', '严重', '警告', '提示'])
  const mixed = levelOptions(types).map((o) => `${o.level}${o.gte ? '+' : ''}`)
  assert.deepEqual(mixed, ['严重+', '警告+', 'P0+', 'P1+', 'P2+', '严重', '警告', '提示', 'P0', 'P1', 'P2', 'P3'])
  assert.equal(levelOptions([]).length, 5, '没有类型时按默认三档')
})

test('状态与级别筛选转成查询参数，空条件不传', () => {
  const now = Date.parse('2026-12-04T08:00:00Z')
  assert.deepEqual(eventQuery({ range: 'all' }, now, {}, 100), { limit: 100 })
  const q = eventQuery({ range: 'h1', hookId: 'h1', type: 'crash', level: { level: '警告', gte: true }, status: 'ignored', q: '  闪退 ' }, now, { space_id: 'w1' }, 50)
  assert.deepEqual(q, { limit: 50, space_id: 'w1', hook_id: 'h1', type: 'crash', level: '警告', level_gte: true, status: 'ignored', since: '2026-12-04T07:00:00.000Z', q: '闪退' })
  const one = eventQuery({ range: 'all', level: { level: 'P1', gte: false }, status: 'new' }, now, { project_id: 'p1' }, 100)
  assert.deepEqual(one, { limit: 100, project_id: 'p1', level: 'P1', status: 'new' })
  assert.equal(rangeSince('week', now), '2026-11-27T08:00:00.000Z')
  assert.equal(rangeSince('all', now), undefined)
})

test('清除筛选只看时间范围以外的条件', () => {
  assert.equal(filterActive({ range: 'h1' }), false)
  assert.equal(filterActive({ range: 'all', status: 'new' }), true)
  assert.equal(filterActive({ range: 'all', hookId: 'x' }), true)
  assert.equal(filterActive({ range: 'all', hookId: 'x' }, true), false, '单个地址里固定的来源不算筛选')
  assert.equal(filterActive({ range: 'all', q: '  ' }), false)
})

test('工作空间范围按项目分组，保持顺序', () => {
  const g = groupByProject([
    { id: 'a', project_id: 'p1', project_name: 'rollcall-squad' },
    { id: 'b', project_id: 'p2', project_name: 'kitestring' },
    { id: 'c', project_id: 'p1', project_name: 'rollcall-squad' },
  ])
  assert.deepEqual(g.map((x) => [x.name, x.items.map((i) => i.id)]), [['rollcall-squad', ['a', 'c']], ['kitestring', ['b']]])
})

test('地址是否完整：未配访问地址时只有相对路径，不补全', () => {
  assert.equal(urlPartial({ url: '/in/abc', url_complete: false }), true)
  assert.equal(urlPartial({ url: 'https://h.example/in/abc', url_complete: true }), false)
  assert.equal(urlPartial({ url: '', url_complete: false }), false, '未批准没有地址')
})

// 编辑态的审批去向（D-8910）：与 Hub hookRuleSig 一致，原样保留的沿用原状态，新增或改过的唤醒规则保存后直接生效
test('draftNotes 原样保留沿用原状态，改过的唤醒规则直接生效', () => {
  const existing = [
    { event_type: 'container_exit', level: '', actions: ['wake_pm'], has_wake: true, approval_state: 'pending' },
    { event_type: 'mem_high', level: '警告', level_gte: true, actions: ['wake_pm'], has_wake: true, approval_state: 'rejected' },
    { event_type: 'crash', level: '', actions: ['wake_aide'], has_wake: true, approval_state: 'approved' },
    { event_type: '*', level: '', actions: ['archive'], has_wake: false, approval_state: '' },
  ]
  // 换了位置也算原样保留
  const drafts = [existing[1], existing[0], existing[2], existing[3]].map((r) => ({ ...r }))
  assert.deepEqual(draftNotes(drafts, existing), ['keep-rejected', 'keep-pending', '', ''])
  // 改了级别、新增一条唤醒、新增一条只存档
  const changed = [{ ...existing[0], level: '严重' }, { event_type: 'job_failed', level: '', actions: ['wake_wait'] }, { event_type: 'job_done', level: '', actions: ['archive'] }]
  assert.deepEqual(draftNotes(changed, existing), ['apply', 'apply', ''])
  // 同样的规则复制成两条：只有第一条对应原来那条
  assert.deepEqual(draftNotes([existing[0], existing[0]], existing), ['keep-pending', 'apply'])
})
