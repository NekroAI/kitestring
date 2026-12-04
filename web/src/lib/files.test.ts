import { test } from 'node:test'
import assert from 'node:assert/strict'
import { clipLines, csvDelim, decodeText, fmtSize, isImage, isMedia, isolatable, isText, kindOf, langOf, limitFor, parseCSV, previewText, typeLabel, utf8Tail, viewable, viewKind } from './files.ts'

test('只有 PNG / JPEG / GIF / WebP 与 MP4 / WebM / MOV 直接显示，SVG、HTML 是文件', () => {
  assert.equal(isImage('image/png'), true)
  assert.equal(isImage('image/svg+xml'), false)
  assert.equal(isMedia('video/quicktime'), true)
  assert.equal(isMedia('text/html; charset=utf-8'), false)
})

test('文本类能预览，压缩包不能', () => {
  assert.equal(isText({ name: 'gesture.json', mime: 'application/json' }), true)
  assert.equal(isText({ name: 'run.log', mime: 'text/plain; charset=utf-8' }), true)
  assert.equal(isText({ name: 'a.csv', mime: 'application/octet-stream' }), true)
  assert.equal(isText({ name: 'a.md', mime: 'text/markdown; charset=utf-8' }), true)
  assert.equal(isText({ name: 'b.zip', mime: 'application/zip' }), false)
  assert.equal(viewable({ name: 'b.zip', mime: 'application/zip' }), false)
  assert.equal(viewable({ name: 'a.png', mime: 'image/png' }), true)
})

test('文件块的图标、类型、大小', () => {
  assert.equal(kindOf({ name: 'gesture.json', mime: 'application/json' }), 'json')
  assert.equal(kindOf({ name: 'logs.zip', mime: 'application/zip' }), 'archive')
  assert.equal(kindOf({ name: 'a.csv', mime: 'text/csv' }), 'table')
  assert.equal(kindOf({ name: 'notes.txt', mime: 'text/plain' }), 'text')
  assert.equal(typeLabel({ name: 'logs.zip', mime: 'application/zip' }), 'ZIP')
  assert.equal(typeLabel({ name: 'README', mime: 'text/plain; charset=utf-8' }), 'PLAIN')
  assert.equal(fmtSize(512), '512 B')
  assert.equal(fmtSize(1536), '1.5 KB')
  assert.equal(fmtSize(3 * 1024 * 1024), '3.0 MB')
  assert.equal(fmtSize(1.5 * 1024 * 1024 * 1024), '1.5 GB')
})

test('上传上限按类型取', () => {
  const l = { upload_image_mb: 10, upload_video_mb: 50, upload_file_mb: 20 }
  assert.deepEqual(limitFor('application/json', l), { kind: 'file', mb: 20 })
  assert.deepEqual(limitFor('image/png', l), { kind: 'image', mb: 10 })
  assert.deepEqual(limitFor('', l), { kind: 'file', mb: 20 })
  assert.deepEqual(limitFor('image/svg+xml', l), { kind: 'file', mb: 20 })
})

test('文本预览：完整 JSON 排版，超长截断', () => {
  const p = previewText('{"a":[1,2]}', { name: 'x.json', mime: 'application/json' }, false)
  assert.equal(p.text, '{\n  "a": [\n    1,\n    2\n  ]\n}')
  assert.equal(p.more, false)
  const long = Array.from({ length: 2500 }, (_, i) => `line ${i}`).join('\n')
  const q = previewText(long, { name: 'x.log', mime: 'text/plain' }, false)
  assert.equal(q.lines, 2000)
  assert.equal(q.more, true)
  // 只读了前一段的 JSON 不排版
  assert.equal(previewText('{"a":', { name: 'x.json', mime: 'application/json' }, true).text, '{"a":')
})

test('查看器按类型分派（R-585）：扩展名优先，Agent 上传的 octet-stream 也认得出', () => {
  const k = (name: string, mime = 'application/octet-stream') => viewKind({ name, mime })
  assert.equal(k('a.png', 'image/png'), 'image')
  assert.equal(k('a.mp4', 'video/mp4'), 'video')
  assert.equal(k('消息全文.md', 'text/markdown; charset=utf-8'), 'markdown')
  assert.equal(k('notes.MD'), 'markdown')
  assert.equal(k('README', 'text/markdown'), 'markdown')
  assert.equal(k('a.csv', 'text/csv'), 'csv')
  assert.equal(k('a.tsv'), 'csv')
  assert.equal(k('report.pdf'), 'pdf')
  assert.equal(k('x', 'application/pdf'), 'pdf')
  assert.equal(k('index.html', 'text/html; charset=utf-8'), 'html')
  assert.equal(k('logo.svg', 'image/svg+xml'), 'svg')
  assert.equal(k('a.mp3', 'audio/mpeg'), 'audio')
  assert.equal(k('main.go'), 'code')
  assert.equal(k('Dockerfile'), 'code')
  assert.equal(k('data.json', 'application/json'), 'code')
  assert.equal(k('run.log', 'text/plain'), 'text')
  assert.equal(k('README', 'text/plain; charset=utf-8'), 'text')
  assert.equal(k('a.zip', 'application/zip'), 'other')
  assert.equal(k('a.docx'), 'other')
  assert.equal(k('a.heic', 'image/heic'), 'other')
  assert.equal(langOf('a.tsx'), 'typescript')
  assert.equal(langOf('a.txt'), '')
  assert.equal(isolatable({ name: 'a.html', mime: 'text/html' }), true)
  assert.equal(isolatable({ name: 'a.md', mime: 'text/markdown' }), false)
})

test('编码：UTF-8 严格解码，失败改 GB18030；认 BOM；截断的半个字不算失败', () => {
  const utf8 = new TextEncoder().encode('中文内容')
  assert.deepEqual(decodeText(utf8), { text: '中文内容', encoding: 'UTF-8' })
  // 「中文」的 GBK 编码
  const gbk = Uint8Array.from([0xd6, 0xd0, 0xce, 0xc4])
  assert.deepEqual(decodeText(gbk), { text: '中文', encoding: 'GB18030' })
  assert.deepEqual(decodeText(Uint8Array.from([0xef, 0xbb, 0xbf, 0x61])), { text: 'a', encoding: 'UTF-8' })
  assert.equal(decodeText(Uint8Array.from([0xff, 0xfe, 0x61, 0x00])).encoding, 'UTF-16LE')
  // 从「中文内容」截掉最后一个字的后两个字节：半个「容」字
  const cut = utf8.subarray(0, utf8.length - 2)
  assert.equal(utf8Tail(cut), 1)
  assert.equal(utf8Tail(utf8), 0)
  assert.deepEqual(decodeText(cut, true), { text: '中文内', encoding: 'UTF-8' })
  // 不是截取的，末尾半个字就是坏的 UTF-8
  assert.equal(decodeText(cut).encoding, 'GB18030')
})

test('截断：最多显示若干行，字节截断时丢掉最后不完整的一行', () => {
  assert.deepEqual(clipLines('a\nb\nc\n', 5), { text: 'a\nb\nc', lines: 3, more: false })
  assert.deepEqual(clipLines('a\nb\nc', 2), { text: 'a\nb', lines: 2, more: true })
  assert.deepEqual(clipLines('a\nb\nhal', 10, true), { text: 'a\nb', lines: 2, more: true })
})

test('CSV：引号、引号里的分隔符与换行、CRLF、行数上限', () => {
  assert.deepEqual(parseCSV('a,b\r\n1,"x, y"\n2,"多\n行"\n3,"say ""hi"""\n').rows, [
    ['a', 'b'],
    ['1', 'x, y'],
    ['2', '多\n行'],
    ['3', 'say "hi"'],
  ])
  assert.deepEqual(parseCSV('a\tb\n1\t2', '\t').rows, [
    ['a', 'b'],
    ['1', '2'],
  ])
  assert.deepEqual(parseCSV('\ufeffh\n1').rows, [['h'], ['1']])
  const many = Array.from({ length: 10 }, (_, i) => String(i)).join('\n')
  const p = parseCSV(many, ',', 3)
  assert.equal(p.rows.length, 3)
  assert.equal(p.more, true)
  assert.equal(parseCSV('a\nb\n', ',', 2).more, false)
  assert.equal(csvDelim('a.tsv', 'x,y'), '\t')
  assert.equal(csvDelim('a.csv', 'a;b;c\n1;2;3'), ';')
  assert.equal(csvDelim('a.csv', 'a,b\n1,2'), ',')
})
