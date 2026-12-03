import { test } from 'node:test'
import assert from 'node:assert/strict'
import { answerNote, currentPicks, hasStructuredPointsAnswer, hasVisualOptions, isApprovalReject, isPointDeviated, normalizePointNotes, optionsGridClass, picksText, pointNoteAt, pointReqCode } from './points.ts'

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

test('hasVisualOptions 与 optionsGridClass：纯文字单列、视觉最多 2 列、p.approval 双列、Options 块无图/有图', () => {
  const plainItems = [
    { label: 'A 退潮', desc: '整层遮罩从左往右退', recommended: true },
    { label: 'B 底线', desc: '均匀半透明遮罩' },
    { label: 'C 圆环', desc: '按钮里一圈倒计时圆环' },
    { label: 'D 按钮即进度', desc: '卡片变灰、按钮底色从满到空' },
  ]
  const imgItems = [
    { label: '方案 A', image: { id: 'img-1' } },
    { label: '方案 B', desc: '无图混合项' },
  ]
  const protoItems = [
    { label: '原型 A', prototype: { id: 'proto-1' } },
    { label: '原型 B', prototype: { id: 'proto-2' } },
  ]

  // 1. 纯文字选项（points 非 approval 与 Options 块无图）：单列竖排
  assert.equal(hasVisualOptions(null), false)
  assert.equal(hasVisualOptions([]), false)
  assert.equal(hasVisualOptions(plainItems), false)
  assert.equal(optionsGridClass(plainItems), 'grid grid-cols-1 gap-1.5')

  // 2. 视觉选项（含 image 或 prototype）：窄屏 1 列、宽容器最多 2 列
  assert.equal(hasVisualOptions(imgItems), true)
  assert.equal(hasVisualOptions(protoItems), true)
  assert.equal(optionsGridClass(imgItems), 'grid grid-cols-1 gap-2 @md:grid-cols-2')
  assert.equal(optionsGridClass(protoItems), 'grid grid-cols-1 gap-2 @md:grid-cols-2')

  // 3. p.approval 批准/拒绝子点：保持双列不变
  assert.equal(optionsGridClass(samplePoints[1].items, { approval: true }), 'grid grid-cols-2 gap-2')
})

test('pointReqCode：仅在子点显式指向且与顶层需求不同时返回规范编号', () => {
  assert.equal(pointReqCode({}, 'R-464'), '')
  assert.equal(pointReqCode({ requirement: '  ' }, 'R-464'), '')
  assert.equal(pointReqCode({ requirement: 'R-464' }, 'R-464'), '')
  assert.equal(pointReqCode({ requirement: 'r-464' }, 'R-464'), '')
  assert.equal(pointReqCode({ requirement: 'r-468' }, 'R-464'), 'R-468')
  assert.equal(pointReqCode({ requirement: ' R-468 ' }, ''), 'R-468')
  assert.equal(pointReqCode({ requirement: 'R-468' }, undefined), 'R-468')
})
