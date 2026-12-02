import { test } from 'node:test'
import assert from 'node:assert/strict'
import { answerNote, currentPicks, hasStructuredPointsAnswer, isApprovalReject, isPointDeviated, normalizePointNotes, picksText, pointNoteAt } from './points.ts'

const samplePoints = [
  {
    id: 'b1',
    title: '灰度比例选哪档？',
    caption: '首轮建议小流量观察',
    items: [
      { label: '5%', recommended: true },
      { label: '10%' },
      { label: '20%' },
      { label: '30%' },
      { label: '50%' },
    ],
  },
  {
    id: 'b2',
    title: '同步清理旧索引？',
    caption: '清理期间短暂降级',
    approval: true,
    items: [
      { label: '批准', recommended: true, verdict: 'approved' },
      { label: '拒绝', verdict: 'rejected' },
    ],
  },
]

test('currentPicks：默认选推荐项（含批准型子点默认批准），支持草稿覆盖', () => {
  assert.deepEqual(currentPicks({ points: samplePoints }), [0, 0])
  assert.deepEqual(currentPicks({ points: samplePoints }, [2, 1]), [2, 1])
  assert.deepEqual(currentPicks({ points: [{ items: [{ label: 'A' }, { label: 'B' }] }] }), [-1])
})

test('isApprovalReject 与 isPointDeviated：准确识别批准拒绝与偏离推荐', () => {
  assert.equal(isApprovalReject(samplePoints[1], 0), false)
  assert.equal(isApprovalReject(samplePoints[1], 1), true)
  assert.equal(isApprovalReject(samplePoints[0], 1), false)

  assert.equal(isPointDeviated(samplePoints[0], 0), false)
  assert.equal(isPointDeviated(samplePoints[0], 1), true)
  assert.equal(isPointDeviated(samplePoints[1], 0), false)
  assert.equal(isPointDeviated(samplePoints[1], 1), true)
})

test('normalizePointNotes：去空白、对齐长度、全空返回 undefined', () => {
  assert.equal(normalizePointNotes(2, ['', '  ']), undefined)
  assert.deepEqual(normalizePointNotes(2, [' 首小时盯监控 ', '']), ['首小时盯监控', ''])
  assert.deepEqual(normalizePointNotes(2, ['a', 'b', 'c']), ['a', 'b'])
})

test('answerNote：兼容老格式多点、带逐点附言的新格式、整条拒绝与普通单选', () => {
  // 新格式带逐点附言 + 整条附言
  assert.equal(
    answerNote({
      points: samplePoints,
      answer: '按以下选择：\n1. 灰度比例选哪档？ → 10%（附言：首小时盯错误率）\n2. 同步清理旧索引？ → 拒绝（附言：低峰期再清）\n附言：灰度稳定后再全量',
    }),
    '灰度稳定后再全量',
  )
  // 新格式只有逐点附言、无整条附言
  assert.equal(
    answerNote({
      points: samplePoints,
      answer: '按以下选择：\n1. 灰度比例选哪档？ → 10%（附言：首小时盯错误率）\n2. 同步清理旧索引？ → 批准',
    }),
    '',
  )
  // 老格式批准类多点 + 整条附言
  assert.equal(
    answerNote({
      approval: true,
      points: samplePoints,
      answer: '批准，按以下选择：\n1. 灰度比例选哪档？ → 5%\n2. 同步清理旧索引？ → 批准\n附言：其余按方案来',
    }),
    '其余按方案来',
  )
  // 批准类多点整体拒绝
  assert.equal(
    answerNote({
      approval: true,
      verdict: 'rejected',
      points: samplePoints,
      answer: '拒绝：方向需要先对齐',
    }),
    '方向需要先对齐',
  )
  // 普通单选决策
  assert.equal(
    answerNote({
      options: ['方案 A', '方案 B'],
      answer: '方案 A；先小范围试点',
    }),
    '先小范围试点',
  )
})

test('picksText、pointNoteAt 与 hasStructuredPointsAnswer', () => {
  assert.equal(picksText({ approval: true, points: samplePoints }, [1, 1], '下周再看', '批准'), '批准 · 10% / 拒绝 · 下周再看')
  assert.equal(pointNoteAt({ point_notes: [' 盯日志 ', ''] }, 0), '盯日志')
  assert.equal(pointNoteAt({ point_notes: [' 盯日志 ', ''] }, 1), '')
  assert.equal(hasStructuredPointsAnswer({ points: samplePoints, choices: [0, 1] }), true)
  assert.equal(hasStructuredPointsAnswer({ approval: true, verdict: 'rejected', points: samplePoints }), true)
  assert.equal(hasStructuredPointsAnswer({ points: samplePoints }), false)
})
