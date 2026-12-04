// 绝对时间（R-558）：按 docs/copywriting.md 3.9，今天「14:05」，今年「11 月 5 日 14:05」，跨年「2025 年 11 月 5 日」。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { formatAbs, formatAbsDate } from './absTime.ts'

const now = new Date(2026, 11, 4, 16, 2).getTime()
const at = (y: number, mo: number, d: number, h = 0, mi = 0) => new Date(y, mo - 1, d, h, mi).getTime()

test('formatAbs：今天、今年、跨年三种写法', () => {
  assert.equal(formatAbs(at(2026, 12, 4, 14, 5), now), '14:05')
  assert.equal(formatAbs(at(2026, 11, 5, 14, 5), now), '11 月 5 日 14:05')
  assert.equal(formatAbs(at(2025, 11, 5, 14, 5), now), '2025 年 11 月 5 日')
})

test('formatAbs：跨午夜边界', () => {
  assert.equal(formatAbs(at(2026, 12, 4, 0, 0), now), '00:00')
  assert.equal(formatAbs(at(2026, 12, 3, 23, 59), now), '12 月 3 日 23:59')
  // 跨年边界：now 在 1 月 1 日凌晨，昨晚 23:59 属于上一年
  const ny = at(2027, 1, 1, 0, 1)
  assert.equal(formatAbs(at(2026, 12, 31, 23, 59), ny), '2026 年 12 月 31 日')
  assert.equal(formatAbs(at(2027, 1, 1, 0, 0), ny), '00:00')
})

test('formatAbsDate：只写日期', () => {
  assert.equal(formatAbsDate(at(2026, 11, 5, 14, 5), now), '11 月 5 日')
  assert.equal(formatAbsDate(at(2025, 11, 5, 14, 5), now), '2025 年 11 月 5 日')
})

// 防回退：源码里不再用 month: '2-digit' 这类拼法产出「12/04, 14:05」「11-03 17:35」。
test('源码里没有 2-digit 月日拼法', () => {
  const root = new URL('..', import.meta.url).pathname
  const bad: string[] = []
  const walk = (dir: string) => {
    for (const n of readdirSync(dir)) {
      const p = join(dir, n)
      if (statSync(p).isDirectory()) walk(p)
      else if (/\.tsx?$/.test(n) && !n.endsWith('.test.ts')) {
        readFileSync(p, 'utf8').split('\n').forEach((line, i) => {
          if (/(month|day)\s*:\s*'2-digit'/.test(line)) bad.push(`${p}:${i + 1}`)
        })
      }
    }
  }
  walk(root)
  assert.deepEqual(bad, [])
})
