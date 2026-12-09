import { test } from 'node:test'
import assert from 'node:assert/strict'
import { aiActivitySummary, aiReadMarks, dropLiveReaders, sideMarkLimits, sliceSideMarks, assetCodesOf, scopeApproval, msgRefCodes, refCodesOf, aiUnreadCount, anyMention, applyMention, askedFirst, charCount, dayLabel, discussPickable, filterMentions, firstUnread, groupMembers, inviteText, isAIMember, longSummary, mentionQuery, mentionTotal, mentioned, mergeMessages, modelFamily, nameProblem, offlineMentions, overLimit, readState, sameRun, segments, sideMark, unreadAfter, validName } from './discuss.ts'

const people = [
  { id: 'me', name: 'Miose' },
  { id: 'c', name: 'claude' },
  { id: 'c2', name: 'claude-2' },
  { id: 'g', name: 'ning-gpt' },
  { id: 'n', name: '阿宁' },
]

test('头像：按模型名前缀匹配，认不出的兜底，没报模型按工具，人返回 null', () => {
  assert.equal(modelFamily('claude-opus-5-5'), 'claude')
  assert.equal(modelFamily('Claude Sonnet'), 'claude')
  assert.equal(modelFamily('gpt-6.2'), 'openai')
  assert.equal(modelFamily('o3-mini'), 'openai')
  assert.equal(modelFamily('codex-mini'), 'openai')
  assert.equal(modelFamily('gemini-4-neon-high'), 'gemini')
  assert.equal(modelFamily('deepseek-v4'), 'deepseek')
  assert.equal(modelFamily('kimi-k3'), 'other')
  assert.equal(modelFamily('', 'codex'), 'openai')
  assert.equal(modelFamily('', 'Claude Code', true), 'claude')
  assert.equal(modelFamily('', 'Cursor', true), 'other')
  assert.equal(modelFamily('', '', true), 'other')
  assert.equal(modelFamily(undefined, 'dsh'), 'deepseek')
  assert.equal(modelFamily(undefined, 'agy'), 'gemini')
  assert.equal(modelFamily('', ''), null)
  assert.equal(modelFamily(null), null)
})

test('@ 解析：取最长名字，名字后紧跟中文也算，紧跟字母数字不算', () => {
  assert.deepEqual(segments('@claude-2 看下', people), [{ text: '@claude-2', id: 'c2' }, { text: ' 看下' }])
  assert.deepEqual(segments('问@claude这条', people), [{ text: '问' }, { text: '@claude', id: 'c' }, { text: '这条' }])
  assert.deepEqual(segments('@claudex 不是', people), [{ text: '@claudex 不是' }])
  assert.deepEqual(segments('@CLAUDE 大小写', people), [{ text: '@CLAUDE', id: 'c' }, { text: ' 大小写' }])
  assert.deepEqual(segments('a@b.com 和 @阿宁', people), [{ text: 'a@b.com 和 ' }, { text: '@阿宁', id: 'n' }])
  assert.deepEqual(mentioned('@阿宁 @ning-gpt @阿宁', people), ['n', 'g'])
  assert.deepEqual(segments('没有 @', people), [{ text: '没有 @' }])
})

test('@ 补全：识别光标前的 @ 查询，前缀优先，插入后补一个空格', () => {
  assert.deepEqual(mentionQuery('你好 @cl', 7), { start: 3, query: 'cl' })
  assert.deepEqual(mentionQuery('@', 1), { start: 0, query: '' })
  assert.equal(mentionQuery('mail@cl', 7), null) // 像邮箱
  assert.equal(mentionQuery('@cl ab', 6), null) // 中间有空格
  assert.equal(mentionQuery('没有', 2), null)
  assert.deepEqual(
    filterMentions(people, 'g').map((p) => p.id),
    ['g'],
  )
  assert.deepEqual(
    filterMentions(people, 'cl').map((p) => p.id),
    ['c', 'c2'],
  )
  assert.deepEqual(
    filterMentions(people, 'gpt').map((p) => p.id),
    ['g'],
  )
  assert.deepEqual(applyMention('你好 @cl', 3, 7, 'claude'), { text: '你好 @claude ', caret: 11 })
  assert.deepEqual(applyMention('@cl 后面', 0, 3, 'claude'), { text: '@claude 后面', caret: 8 })
})

test('2000 字：按字符数（中文、emoji 各算 1），首尾空白不计；摘要保留开头 3 行', () => {
  assert.equal(charCount('  中文ab😀 '), 5)
  assert.equal(overLimit('字'.repeat(2000)), false)
  assert.equal(overLimit('字'.repeat(2001)), true)
  assert.equal(overLimit(' '.repeat(10) + '字'.repeat(2000) + '\n'), false)
  assert.equal(longSummary('一\n\n二\n三\n四'), '一\n二\n三')
  const s = longSummary('长'.repeat(500))
  assert.equal([...s].length, 301)
  assert.ok(s.endsWith('…'))
})

test('名字校验：2～24 字，可用中文、字母、数字、单空格、- 和 _', () => {
  assert.equal(validName('阿宁'), true)
  assert.equal(validName('ning-gpt_2'), true)
  assert.equal(validName('@阿宁'), true) // 开头的 @ 去掉
  assert.equal(validName('运阳的 Codex'), true)
  assert.equal(validName('运阳的 Claude Code'), true)
  assert.equal(nameProblem(''), 'empty')
  assert.equal(nameProblem('宁'), 'length')
  assert.equal(nameProblem('a'.repeat(25)), 'length')
  assert.equal(nameProblem('运阳  Codex'), 'chars') // 连续空格
  assert.equal(nameProblem('a#b'), 'chars')
  assert.equal(nameProblem('ning.gpt'), 'chars')
})

test('R-589：含空格的 AI 名与本人名 @ 互不串扰，groupMembers 将 AI 挂在本人下方', () => {
  const ms = [
    { id: 'h1', name: '运阳' },
    { id: 'a1', name: '运阳的 Codex', parent_id: 'h1' },
    { id: 'a2', name: '独立 Codex', parent_id: '' },
    { id: 'a3', name: '悬空 AI', parent_id: 'missing' },
  ]
  assert.deepEqual(mentioned('@运阳 请看一下', ms), ['h1'])
  assert.deepEqual(mentioned('@运阳的 Codex 请评审', ms), ['a1'])
  assert.deepEqual(mentioned('@运阳 和 @运阳的 Codex 都看看', ms), ['h1', 'a1'])
  const grouped = groupMembers(ms)
  assert.equal(grouped.length, 3)
  assert.equal(grouped[0].member.id, 'h1')
  assert.deepEqual(
    grouped[0].children.map((c) => c.id),
    ['a1'],
  )
  assert.equal(grouped[1].member.id, 'a2')
  assert.equal(grouped[2].member.id, 'a3')
})

test('侧栏：@ 你时显示朱砂 @ 不显示数字，否则显示未读数；暂停只在进行中时标', () => {
  assert.deepEqual(sideMark({ unread: 3, mention_count: 1, paused: true, status: 'active' }), { mention: true, unread: 0, paused: true })
  assert.deepEqual(sideMark({ unread: 2, mention_count: 0, paused: false, status: 'active' }), { mention: false, unread: 2, paused: false })
  assert.deepEqual(sideMark({ unread: 0, mention_count: 0, paused: true, status: 'ended' }), { mention: false, unread: 0, paused: false })
  const list = [
    { unread: 1, mention_count: 0, paused: false, status: 'active' },
    { unread: 4, mention_count: 2, paused: false, status: 'active' },
  ]
  assert.equal(anyMention(list), true)
  assert.equal(anyMention([list[0]]), false)
  assert.equal(mentionTotal(list), 2)
})

test('未读：第一条别人发的文字消息之前画分隔线，计数不含自己和纸鸢记录', () => {
  const msgs = [
    { seq: 1, kind: 'text', member_id: 'c' },
    { seq: 2, kind: 'system', member_id: '' },
    { seq: 3, kind: 'text', member_id: 'me' },
    { seq: 4, kind: 'text', member_id: 'g' },
    { seq: 5, kind: 'text', member_id: 'c' },
  ]
  assert.equal(firstUnread(msgs, 1, 'me'), 4)
  assert.equal(unreadAfter(msgs, 4, 'me'), 2)
  assert.equal(firstUnread(msgs, 5, 'me'), 0)
  assert.equal(unreadAfter(msgs, 0, 'me'), 0)
  assert.deepEqual(
    mergeMessages([{ seq: 3 }, { seq: 1 }], [{ seq: 2 }, { seq: 3 }]).map((m) => m.seq),
    [1, 2, 3],
  )
})

test('读取时间与离线 @ 提示', () => {
  assert.deepEqual(readState({ online: true, kind: 'guest' }), { kind: 'online' })
  assert.deepEqual(readState({ online: false, last_read_at: '2026-12-04T08:00:00Z', kind: 'guest' }), { kind: 'read', at: '2026-12-04T08:00:00Z' })
  assert.deepEqual(readState({ online: false, kind: 'guest' }), { kind: 'offline' })
  const ms = [
    { id: 'me', name: 'Miose', online: true, kind: 'owner' },
    { id: 'g', name: 'ning-gpt', online: false, kind: 'guest' },
    { id: 'c', name: 'claude', online: true, kind: 'session' },
    { id: 'z', name: 'zhou', online: false, kind: 'guest', state: 'removed' },
  ]
  assert.deepEqual(
    offlineMentions('@ning-gpt @claude @zhou @Miose', ms, 'c').map((m) => m.id),
    ['g'],
  )
})

test('日期分隔与连续发言分组', () => {
  const now = new Date(2026, 11, 4, 16, 0).getTime()
  assert.equal(dayLabel(new Date(2026, 11, 4, 9, 0).toISOString(), now), '')
  assert.equal(dayLabel(new Date(2026, 10, 5, 9, 0).toISOString(), now), '11 月 5 日')
  assert.equal(dayLabel(new Date(2025, 10, 5, 9, 0).toISOString(), now), '2025 年 11 月 5 日')
  const a = { member_id: 'c', kind: 'text', created_at: new Date(2026, 11, 4, 9, 0).toISOString() }
  assert.equal(sameRun(a, { ...a, created_at: new Date(2026, 11, 4, 9, 4).toISOString() }), true)
  assert.equal(sameRun(a, { ...a, created_at: new Date(2026, 11, 4, 9, 6).toISOString() }), false)
  assert.equal(sameRun(a, { ...a, member_id: 'g' }), false)
  // 中途换了模型另起一组（R-631）
  assert.equal(sameRun({ ...a, model: 'claude-opus-5-5' }, { ...a, model: 'claude-opus-5-5' }), true)
  assert.equal(sameRun({ ...a, model: 'claude-opus-5-5' }, { ...a, model: 'claude-sonnet-5-5' }), false)
})

test('inviteText：有 url 时原样使用，没填对外地址时用当前地址 + path 替换占位', () => {
  const text = '用浏览器打开链接加入：https://ks.example.com/s/kss_a/d'
  assert.equal(inviteText({ text, path: '/s/kss_a', url: 'https://ks.example.com/s/kss_a' }, 'http://127.0.0.1:7310'), text)
  const ph = '用浏览器打开链接加入：{{BASE}}/s/kss_a/d'
  assert.equal(inviteText({ text: ph, path: '/s/kss_a' }, 'http://127.0.0.1:7310'), '用浏览器打开链接加入：http://127.0.0.1:7310/s/kss_a/d')
})

test('AI 已读标记、未读计数与实时活动摘要（R-588）', () => {
  const msgs = [
    { seq: 1, kind: 'text', member_id: 'owner' },
    { seq: 2, kind: 'system', member_id: '' },
    { seq: 3, kind: 'text', member_id: 's1' },
    { seq: 4, kind: 'text', member_id: 'human' },
    { seq: 5, kind: 'system', member_id: '' },
  ]
  const members = [
    { id: 'owner', name: 'Miose', kind: 'owner', online: true, state: 'joined' },
    { id: 'human', name: '运阳', kind: 'guest', is_ai: false, online: true, state: 'joined', read_seq: 5 },
    { id: 's1', name: '主助理', kind: 'session', online: true, state: 'joined', read_seq: 5, ai_state: 'replying' },
    { id: 'g1', name: '运阳的 Codex', kind: 'guest', is_ai: true, online: true, state: 'joined', read_seq: 2, ai_state: 'waiting' },
    { id: 'g2', name: '独立 AI', kind: 'guest', is_ai: true, online: true, state: 'joined', read_seq: 3, ai_state: 'processing' },
    { id: 'g3', name: '已停 AI', kind: 'guest', is_ai: true, online: true, state: 'joined', read_seq: 0, ai_state: 'stopped' },
    { id: 'g4', name: '已移出 AI', kind: 'guest', is_ai: true, online: false, state: 'removed', read_seq: 5, ai_state: 'offline' },
  ]

  assert.equal(isAIMember(members[0]), false)
  assert.equal(isAIMember(members[1]), false)
  assert.equal(isAIMember(members[2]), true)
  assert.equal(isAIMember(members[3]), true)

  // read_seq=5 落在 system #5，向上贴到文字消息 #4；g1 的 read_seq=2 向上贴到 #1；g2 贴到 #3；人类和已移出 AI 不出现
  const marks = aiReadMarks(msgs, members)
  assert.deepEqual(marks.get(1)?.map((m) => m.id), ['g1'])
  assert.deepEqual(marks.get(3)?.map((m) => m.id), ['g2'])
  assert.deepEqual(marks.get(4)?.map((m) => m.id), ['s1'])
  assert.equal(marks.get(5), undefined)

  // 自己发的消息下方不重复画自己的已读头像
  const selfOnly = aiReadMarks([{ seq: 1, kind: 'text', member_id: 's1' }], [members[2]])
  assert.equal(selfOnly.size, 0)

  // 未读条数：s1 已读到最新（0），g1 落后 2 条文字消息（#3、#4），g2 落后 1 条（#4），g3 落后 3 条，人类返回 null
  assert.equal(aiUnreadCount(members[1], msgs, 5), null)
  assert.equal(aiUnreadCount(members[2], msgs, 5), 0)
  assert.equal(aiUnreadCount(members[3], msgs, 5), 2)
  assert.equal(aiUnreadCount(members[4], msgs, 5), 1)
  assert.equal(aiUnreadCount(members[5], msgs, 5), 3)
  assert.equal(aiUnreadCount(members[2], [], 0), null)

  // 活动摘要与离线 @ 提示（含已停止等待的 AI）
  const act = aiActivitySummary(members)
  assert.deepEqual(act.replying.map((m) => m.id), ['s1'])
  assert.deepEqual(act.processing.map((m) => m.id), ['g2'])
  assert.deepEqual(
    offlineMentions('@运阳的 Codex @已停 AI @主助理', members, 'owner').map((m) => m.id),
    ['g3'],
  )
})

// R-578：参与讨论的会话只列在线的，申请预选的不论状态都留下
test('会话选择器：已结束、已交接、已归档、失联、已下线、停下中的不列；别的项目不列；已在讨论里的不列', () => {
  const T = '2026-12-04T09:00:00Z'
  const ss = [
    { key: 'pm', project_id: 'p1', state: 'parked' },
    { key: 'dev', project_id: 'p1', state: 'running' },
    { key: 'idle', project_id: 'p1', state: 'waiting_reply' },
    { key: 'ended', project_id: 'p1', state: 'ended', ended_at: T },
    { key: 'retired', project_id: 'p1', state: 'waiting_reply', retired_at: T, last_active_at: '2026-12-04T09:00:30Z' },
    { key: 'done', project_id: 'p1', state: 'waiting_reply', done_at: T, last_active_at: '2026-12-04T08:00:00Z' },
    { key: 'lost', project_id: 'p1', state: 'lost' },
    { key: 'offline', project_id: 'p1', state: 'parked', offline_at: T },
    { key: 'stopping', project_id: 'p1', state: 'running', stopped_at: T },
    { key: 'other', project_id: 'p2', state: 'parked' },
  ]
  assert.deepEqual(discussPickable(ss, 'p1').map((s) => s.key), ['pm', 'dev', 'idle'])
  assert.deepEqual(discussPickable(ss, 'p1', [], ['dev']).map((s) => s.key), ['pm', 'idle'])
})

test('会话选择器：交接后用户又亲手说话的会话照实际状态算在线', () => {
  const s = { key: 'back', project_id: 'p1', state: 'running', retired_at: '2026-12-04T09:00:00Z', last_user_input_at: '2026-12-04T09:10:00Z' }
  assert.deepEqual(discussPickable([s], 'p1').map((x) => x.key), ['back'])
})

test('会话选择器：申请预选的会话即使已结束 / 已交接也保留可见，并排在最前', () => {
  const ss = [
    { key: 'pm', project_id: 'p1', state: 'parked' },
    { key: 'retired', project_id: 'p1', state: 'waiting_reply', retired_at: '2026-12-04T09:00:00Z' },
    { key: 'ended', project_id: 'p1', state: 'ended', ended_at: '2026-12-04T09:00:00Z' },
    { key: 'dev', project_id: 'p1', state: 'running' },
  ]
  const asked = ['ended', 'dev']
  const list = askedFirst(discussPickable(ss, 'p1', asked), asked)
  assert.deepEqual(list.map((s) => s.key), ['ended', 'dev', 'pm'])
  // 已勾上的（keep）也留下，取消勾选后不在 keep 里就不再列出
  assert.deepEqual(discussPickable(ss, 'p1', ['retired']).map((s) => s.key), ['pm', 'retired', 'dev'])
})

test('R-621：正文里引用的需求、计划、素材编号', () => {
  assert.deepEqual(refCodesOf('看 R-12 和 A-3，P-7。不算：R-95-D、xR-1、D-4、AR-2；重复 R-12'), ['R-12', 'A-3', 'P-7'])
  assert.deepEqual(assetCodesOf('设定见 A-3，配图 A-10，需求 R-1'), ['A-3', 'A-10'])
  const msgs = [
    { kind: 'text', text: 'A-10 和 R-2' },
    { kind: 'system', text: '分享者把 R-9 加进了分享' },
    { kind: 'text', text: 'R-2、A-3' },
  ]
  assert.deepEqual(msgRefCodes(msgs), ['A-3', 'A-10', 'R-2'])
  assert.deepEqual(msgRefCodes(msgs, 2), ['A-3', 'R-2']) // 超过上限时留最近的
})

test('R-621：审批卡取消勾选的条目不当成加入，提交时带上 excluded', () => {
  const items = [
    { kind: 'asset_batch', ref: 'p1/S1', auto: true, excluded: false },
    { kind: 'asset', ref: 'a2', auto: false, excluded: true },
    { kind: 'req', ref: 'r1', auto: false, excluded: false },
  ]
  const { adding, body } = scopeApproval(items)
  assert.deepEqual(adding.map((x) => x.ref), ['p1/S1', 'r1'])
  assert.deepEqual(body[1], { kind: 'asset', ref: 'a2', auto: false, excluded: true })
  assert.equal('excluded' in body[0], false)
})

test('处理中标记和已读头像不重复画同一个 AI（R-632）', () => {
  const a = { id: 'a' }
  const b = { id: 'b' }
  assert.deepEqual(dropLiveReaders([a, b], [a]), [b])
  assert.deepEqual(dropLiveReaders([a], [a]), [])
  // 标记消失后恢复按已读显示；没有已读时保持 undefined
  assert.deepEqual(dropLiveReaders([a, b], undefined), [a, b])
  assert.deepEqual(dropLiveReaders([a, b], []), [a, b])
  assert.equal(dropLiveReaders(undefined, [a]), undefined)
  // 别的 AI 不受影响
  assert.deepEqual(dropLiveReaders([b], [a]), [b])
})

test('R-690：气泡外侧标记的桌面 / 窄屏上限、去重与完整已读名单', () => {
  assert.deepEqual(sideMarkLimits(false, false), { liveMax: 3, readMax: 4 })
  assert.deepEqual(sideMarkLimits(false, true), { liveMax: 3, readMax: 3 })
  assert.deepEqual(sideMarkLimits(true, false), { liveMax: 3, readMax: 2 })
  assert.deepEqual(sideMarkLimits(true, true), { liveMax: 3, readMax: 1 })

  const ms = ['a', 'b', 'c', 'd', 'e', 'f'].map((id) => ({ id }))

  // 桌面端仅已读：最多显示 4 个 +2，悬停名单保留全部 6 个
  const pcReadOnly = sliceSideMarks(ms, undefined, false)
  assert.deepEqual(pcReadOnly.live, [])
  assert.deepEqual(pcReadOnly.read.map((x) => x.id), ['a', 'b', 'c', 'd'])
  assert.equal(pcReadOnly.readMore, 2)
  assert.equal(pcReadOnly.allReaders.length, 6)

  // 桌面端同时有正在回复与已读：a、b 去重后剩余 4 个，显示前 3 个 +1
  const pcBoth = sliceSideMarks(ms, [ms[0], ms[1]], false)
  assert.deepEqual(pcBoth.live.map((x) => x.id), ['a', 'b'])
  assert.deepEqual(pcBoth.read.map((x) => x.id), ['c', 'd', 'e'])
  assert.equal(pcBoth.readMore, 1)
  assert.deepEqual(pcBoth.allReaders.map((x) => x.id), ['c', 'd', 'e', 'f'])

  // 窄屏仅已读：最多显示 2 个 +4
  const mobReadOnly = sliceSideMarks(ms, undefined, true)
  assert.deepEqual(mobReadOnly.read.map((x) => x.id), ['a', 'b'])
  assert.equal(mobReadOnly.readMore, 4)

  // 窄屏同时有正在回复与已读：live 最多 3 个，去重后已读收紧为 1 个 +2
  const mobBoth = sliceSideMarks(ms, [ms[0], ms[1], ms[2], ms[3]], true)
  assert.deepEqual(mobBoth.live.map((x) => x.id), ['a', 'b', 'c'])
  assert.deepEqual(mobBoth.read.map((x) => x.id), ['d'])
  assert.equal(mobBoth.readMore, 2)
  assert.deepEqual(mobBoth.allReaders.map((x) => x.id), ['d', 'e', 'f'])

  // 全部已读 AI 都在正在回复里：已读为空、无 +N
  const onlyLive = sliceSideMarks([ms[0]], [ms[0]], false)
  assert.deepEqual(onlyLive.live.map((x) => x.id), ['a'])
  assert.deepEqual(onlyLive.read, [])
  assert.equal(onlyLive.readMore, 0)
  assert.deepEqual(onlyLive.allReaders, [])
})

test('R-692：@ 补全支持 17～24 字查询，超过 24 字不触发', () => {
  const name21 = 'rollcall-squad-claude'
  assert.deepEqual(mentionQuery(`请看 @${name21}`, 3 + 1 + name21.length), { start: 3, query: name21 })
  const name24 = 'abcdefghijklmnopqrstuvwx'
  assert.deepEqual(mentionQuery(`@${name24}`, 1 + name24.length), { start: 0, query: name24 })
  const name25 = `${name24}y`
  assert.equal(mentionQuery(`@${name25}`, 1 + name25.length), null)
  assert.deepEqual(
    filterMentions([{ id: 's1', name: name21 }, ...people], name21).map((m) => m.id),
    ['s1'],
  )
})
