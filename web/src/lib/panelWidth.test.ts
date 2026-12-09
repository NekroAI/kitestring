import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  asideFitsSideBySide,
  asideSideWidth,
  defaultPanelWidth,
  dragNextWidth,
  panelDragBounds,
  panelKindOf,
  panelWidthStorageKey,
  parseSavedWidth,
  resolvePanelWidth,
} from './panelWidth.ts'

test('宽屏面板默认宽度（R-698）：1440px 保持紧凑，21:9 超宽屏按 vw 舒展', () => {
  assert.equal(panelKindOf(undefined), 'normal')
  assert.equal(panelKindOf(true), 'wide')
  assert.equal(panelKindOf('approval'), 'approval')

  // 1440px 普通桌面保持现有紧凑感
  assert.equal(defaultPanelWidth('normal', 1440), 520)
  assert.equal(defaultPanelWidth('wide', 1440), 640)
  assert.equal(defaultPanelWidth('approval', 1440), 860)

  // 1920px 常规大屏
  assert.equal(defaultPanelWidth('normal', 1920), 538)
  assert.equal(defaultPanelWidth('wide', 1920), 640)
  assert.equal(defaultPanelWidth('approval', 1920), 860)
  assert.equal(defaultPanelWidth('split', 1920), 653)

  // 2560px 21:9
  assert.equal(defaultPanelWidth('normal', 2560), 680)
  assert.equal(defaultPanelWidth('wide', 2560), 819)
  assert.equal(defaultPanelWidth('approval', 2560), 1075)
  assert.equal(defaultPanelWidth('split', 2560), 870)

  // 3440px 21:9 触达上限
  assert.equal(defaultPanelWidth('normal', 3440), 680)
  assert.equal(defaultPanelWidth('wide', 3440), 960)
  assert.equal(defaultPanelWidth('approval', 3440), 1200)
  assert.equal(defaultPanelWidth('split', 3440), 1120)

  // 窄桌面不溢出视口
  assert.equal(defaultPanelWidth('approval', 800), 784)
})

test('左边缘拖拽边界与位移计算：往左拖变宽，不撑爆视口也不压扁左侧列表', () => {
  const bWide = panelDragBounds('wide', 2560)
  assert.equal(bWide.min, 480)
  assert.equal(bWide.max, 2253)

  // 往左拖 120px 变宽 120px
  assert.equal(dragNextWidth(800, 1760, 1640, bWide), 920)
  // 往右拖 200px 变窄 200px
  assert.equal(dragNextWidth(800, 1760, 1960, bWide), 600)
  // 拖出界时夹在边界内
  assert.equal(dragNextWidth(800, 1760, 100, bWide), bWide.max)
  assert.equal(dragNextWidth(800, 1760, 2500, bWide), bWide.min)

  // 资源库分栏保护左侧列表宽度
  const bSplit1920 = panelDragBounds('split', 1920, 1624)
  assert.equal(bSplit1920.min, 460)
  assert.equal(bSplit1920.max, 1104)
  assert.ok(1624 - bSplit1920.max >= 520)

  const bSplit3440 = panelDragBounds('split', 3440, 3144)
  assert.equal(bSplit3440.min, 460)
  assert.equal(bSplit3440.max, 2138)
})

test('持久化宽度回读：跨分辨率自动夹回当前视口安全边界，非法值忽略', () => {
  assert.equal(panelWidthStorageKey('wide'), 'ks.panel.w.wide')
  assert.equal(panelWidthStorageKey('split'), 'ks.panel.w.split')
  assert.equal(parseSavedWidth('920'), 920)
  assert.equal(parseSavedWidth('920.4'), 920)
  assert.equal(parseSavedWidth(''), null)
  assert.equal(parseSavedWidth(null), null)
  assert.equal(parseSavedWidth('abc'), null)
  assert.equal(parseSavedWidth('120'), null)

  // 在 3440 屏拖到 1800px，切回 1440px 屏时自动夹到安全上限
  assert.equal(resolvePanelWidth('wide', 1800, 1440), panelDragBounds('wide', 1440).max)
  // 没存过自定义宽度时走响应式默认
  assert.equal(resolvePanelWidth('wide', null, 2560), 819)
  assert.equal(resolvePanelWidth('split', undefined, 2560, 2264), 870)
})

test('aside 并排阈值与宽度随主面板实时宽度动态计算', () => {
  // 1440px 下 860px approval + 24 + 460 = 1344 <= 1440，可以并排
  assert.equal(asideFitsSideBySide(1440, 860), true)
  assert.equal(asideSideWidth(1440, 860), 556)
  // 拖宽到 1000px 后剩下 416 < 460，转为叠放
  assert.equal(asideFitsSideBySide(1440, 1000), false)
  // 2560px 下 approval 1075px，aside 上限同步放宽到 32vw = 819px
  assert.equal(asideFitsSideBySide(2560, 1075), true)
  assert.equal(asideSideWidth(2560, 1075), 819)
  // 3440px 下 aside 上限为 960px
  assert.equal(asideSideWidth(3440, 1200), 960)
})
