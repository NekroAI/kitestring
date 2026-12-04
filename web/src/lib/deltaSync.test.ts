import assert from 'node:assert/strict'
import { describe, it } from 'node:test'
import { applyListDelta, cmpDecision, cmpRequirement, codeSeq, createDeltaSync } from './deltaSync.ts'

describe('codeSeq / 排序', () => {
  it('按数字序号提取并正确排序（避免 R-100 排在 R-99 后面）', () => {
    assert.equal(codeSeq('R-536'), 536)
    assert.equal(codeSeq('D-9'), 9)
    assert.equal(codeSeq('invalid'), 0)

    const reqs = [
      { id: '1', code: 'R-99', priority: 'P2' },
      { id: '2', code: 'R-100', priority: 'P2' },
      { id: '3', code: 'R-10', priority: 'P0' },
      { id: '4', code: 'R-50', priority: 'P1' },
    ].sort(cmpRequirement)
    assert.deepEqual(
      reqs.map((r) => r.code),
      ['R-10', 'R-50', 'R-100', 'R-99'],
    )

    const decs = [{ code: 'D-9' }, { code: 'D-100' }, { code: 'D-20' }].sort(cmpDecision)
    assert.deepEqual(
      decs.map((d) => d.code),
      ['D-100', 'D-20', 'D-9'],
    )
  })
})

describe('applyListDelta', () => {
  type Req = { id: string; code: string; priority: string; status: string }

  it('局部新增、更新、删除并维持与后端一致的排序', () => {
    const cur: Req[] = [
      { id: 'a', code: 'R-10', priority: 'P1', status: 'ready' },
      { id: 'b', code: 'R-9', priority: 'P2', status: 'ready' },
    ]
    const res = applyListDelta({
      current: cur,
      currentRev: 10,
      delta: {
        rev: 12,
        reset: false,
        items: [
          { id: 'a', code: 'R-10', priority: 'P1', status: 'in_progress' },
          { id: 'c', code: 'R-11', priority: 'P0', status: 'draft' },
        ],
        deleted: ['b'],
      },
      compare: cmpRequirement,
    })
    assert.equal(res.status, 'applied')
    if (res.status !== 'applied') return
    assert.equal(res.rev, 12)
    assert.equal(res.changed, true)
    assert.deepEqual(
      res.list.map((x) => `${x.code}:${x.status}`),
      ['R-11:draft', 'R-10:in_progress'],
    )
  })

  it('无条目变更时保留原数组引用；rev 相同返回 noop', () => {
    const cur: Req[] = [{ id: 'a', code: 'R-10', priority: 'P1', status: 'ready' }]
    const noop = applyListDelta({
      current: cur,
      currentRev: 10,
      delta: { rev: 10, reset: false, items: [], deleted: [] },
      compare: cmpRequirement,
    })
    assert.deepEqual(noop, { status: 'noop', rev: 10 })

    const adv = applyListDelta({
      current: cur,
      currentRev: 10,
      delta: { rev: 15, reset: false, items: [], deleted: [] },
      compare: cmpRequirement,
    })
    assert.equal(adv.status, 'applied')
    if (adv.status !== 'applied') return
    assert.equal(adv.changed, false)
    assert.equal(adv.rev, 15)
    assert.equal(adv.list, cur)
  })

  it('旧响应晚到（delta.rev < currentRev）丢弃不覆盖', () => {
    const res = applyListDelta({
      current: [{ id: 'a', code: 'R-10', priority: 'P1', status: 'done' }],
      currentRev: 20,
      delta: { rev: 18, reset: false, items: [{ id: 'a', code: 'R-10', priority: 'P1', status: 'ready' }] },
      compare: cmpRequirement,
    })
    assert.deepEqual(res, { status: 'stale' })
  })

  it('reset=true 或本地无 rev 时要求回退全量', () => {
    assert.deepEqual(
      applyListDelta({
        current: [],
        currentRev: undefined,
        delta: { rev: 5, reset: false, items: [] },
        compare: cmpRequirement,
      }),
      { status: 'reset' },
    )
    assert.deepEqual(
      applyListDelta({
        current: [],
        currentRev: 5,
        delta: { rev: 9, reset: true },
        compare: cmpRequirement,
      }),
      { status: 'reset' },
    )
  })

  it('决策列表按 limit 截断，且满窗口发生删除时回退全量', () => {
    const cur = [
      { id: '3', code: 'D-3' },
      { id: '2', code: 'D-2' },
    ]
    const added = applyListDelta({
      current: cur,
      currentRev: 10,
      delta: { rev: 11, reset: false, items: [{ id: '4', code: 'D-4' }] },
      compare: cmpDecision,
      limit: 2,
    })
    assert.equal(added.status, 'applied')
    if (added.status === 'applied') {
      assert.deepEqual(
        added.list.map((d) => d.code),
        ['D-4', 'D-3'],
      )
    }

    const delFull = applyListDelta({
      current: cur,
      currentRev: 10,
      delta: { rev: 11, reset: false, deleted: ['2'] },
      compare: cmpDecision,
      limit: 2,
    })
    assert.deepEqual(delFull, { status: 'reset' })
  })
})

describe('createDeltaSync', () => {
  it('单飞串行：在途期间的多次推送合并为下一轮增量，且用更新后的 rev', async () => {
    let rev: number | undefined = 10
    const deltaCalls: number[] = []
    let fullCalls = 0
    let releaseFirst!: () => void

    const ctrl = createDeltaSync({
      getRev: () => rev,
      fetchDelta: async (since) => {
        deltaCalls.push(since)
        if (deltaCalls.length === 1) {
          await new Promise<void>((r) => (releaseFirst = r))
          rev = 12
        } else {
          rev = 15
        }
        return 'applied'
      },
      refetchFull: async () => {
        fullCalls++
      },
    })

    const p1 = ctrl.sync()
    assert.equal(ctrl.busy(), true)
    // 在途期间连续收到 3 次推送
    const p2 = ctrl.sync()
    const p3 = ctrl.sync()
    assert.equal(p1, p2)
    assert.equal(p2, p3)
    releaseFirst()
    await p1

    assert.equal(ctrl.busy(), false)
    assert.deepEqual(deltaCalls, [10, 12])
    assert.equal(fullCalls, 0)
  })

  it('reset / 异常 / forceFull 均正确回退整份拉取', async () => {
    let rev: number | undefined = 10
    let fullCalls = 0
    let mode: 'reset' | 'throw' | 'ok' = 'reset'

    const ctrl = createDeltaSync({
      getRev: () => rev,
      fetchDelta: async () => {
        if (mode === 'throw') throw new Error('network down')
        if (mode === 'reset') return 'reset'
        return 'applied'
      },
      refetchFull: async () => {
        fullCalls++
        rev = 50
      },
    })

    await ctrl.sync()
    assert.equal(fullCalls, 1)

    mode = 'throw'
    await ctrl.sync()
    assert.equal(fullCalls, 2)

    mode = 'ok'
    await ctrl.sync({ forceFull: true })
    assert.equal(fullCalls, 3)
  })
})
