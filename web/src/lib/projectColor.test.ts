import { test } from 'node:test'
import assert from 'node:assert/strict'
import { AUTO_POOL, autoColor, COLOR_KEYS, colorOf, frameRing, isColorKey, PALETTE, spaceCells } from './projectColor.ts'

test('R-535 自动取色池不含朱砂，且都在色板里', () => {
  assert.ok(!AUTO_POOL.includes('cinnabar'))
  for (const k of AUTO_POOL) assert.ok(PALETTE[k])
})

test('R-535 色板与后端 ProjectColors 一致', () => {
  assert.deepEqual(COLOR_KEYS, ['cinnabar', 'amber', 'slate', 'ink', 'violet', 'indigo', 'purple', 'jade', 'teal'])
})

test('R-535 自动取色按 ID 稳定，且从不取到朱砂', () => {
  for (let i = 0; i < 200; i++) {
    const id = `01M${i.toString(36)}XYZ`
    assert.equal(autoColor(id), autoColor(id))
    assert.notEqual(autoColor(id), 'cinnabar')
  }
})

test('R-535 设了颜色用设的，空或不认识的色名回到自动', () => {
  assert.equal(colorOf({ id: 'a', color: 'violet' }), 'violet')
  assert.equal(colorOf({ id: 'a', color: '' }), autoColor('a'))
  assert.equal(colorOf({ id: 'a', color: '#ff0000' }), autoColor('a'))
  assert.equal(colorOf(undefined, 'b'), autoColor('b'))
  assert.equal(isColorKey('ink'), true)
  assert.equal(isColorKey('toString'), false)
})

test('R-535 工作空间印按成员顺序取前 4 个，跳过已删除的成员，成员变化跟着变', () => {
  const ps = [
    { id: 'p1', color: 'cinnabar' },
    { id: 'p2', color: 'amber' },
    { id: 'p3', color: 'slate' },
    { id: 'p4', color: 'ink' },
    { id: 'p5', color: 'violet' },
  ]
  assert.deepEqual(spaceCells(['p2', 'p1'], ps), ['amber', 'cinnabar'])
  assert.deepEqual(spaceCells(['p1', 'gone', 'p3'], ps), ['cinnabar', 'slate'])
  assert.deepEqual(spaceCells(['p1', 'p2', 'p3', 'p4', 'p5'], ps), ['cinnabar', 'amber', 'slate', 'ink'])
  assert.deepEqual(spaceCells([], ps), [])
})

test('R-535 工作空间朱文框印：印框按成员分段、段间留缺口，1 个成员整圈一色，空工作空间淡灰框', () => {
  assert.equal(frameRing([]), 'var(--seal-line-empty)')
  assert.equal(frameRing(['jade']), `var(--seal-line-jade, ${PALETTE.jade[0]})`)
  const two = frameRing(['cinnabar', 'ink'])
  assert.match(two, /^conic-gradient\(from -45deg, /)
  assert.ok(two.includes(`var(--seal-line-cinnabar, ${PALETTE.cinnabar[0]}) 3.5deg 176.5deg`))
  assert.ok(two.includes('transparent 176.5deg 183.5deg'))
  assert.ok(two.includes('var(--seal-line-ink, #57544e) 183.5deg 356.5deg'))
  assert.match(frameRing(['cinnabar', 'amber', 'slate']), /^conic-gradient\(from -60deg, /)
  // 4 个成员：四条边各一段，缺口落在四角（起点 -45°）
  const four = frameRing(['cinnabar', 'amber', 'slate', 'violet'])
  assert.match(four, /^conic-gradient\(from -45deg, /)
  assert.equal(four.match(/transparent/g)?.length, 5)
  assert.ok(four.includes('var(--seal-line-violet, #a88bfa) 273.5deg 356.5deg'))
})
