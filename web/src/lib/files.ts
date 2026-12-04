// 附件类型（R-221）：哪些在页面里直接显示、哪些能预览文字、文件块用什么图标。纯函数，界面在 ui/attach.tsx。
// 只有这几种图片 / 录屏直接显示（与 Hub 的 protocol.InlineMime 一致）；其它文件（包括 SVG、HTML）显示为文件块，点了下载。

const IMAGES = new Set(['image/png', 'image/jpeg', 'image/gif', 'image/webp'])
const VIDEOS = new Set(['video/mp4', 'video/webm', 'video/quicktime'])

const base = (mime: string) => (mime || '').split(';')[0].trim().toLowerCase()
export const isImage = (mime: string) => IMAGES.has(base(mime))
export const isVideo = (mime: string) => VIDEOS.has(base(mime))
// isMedia：图片或录屏，显示缩略图
export const isMedia = (mime: string) => isImage(mime) || isVideo(mime)

export const ext = (name: string) => {
  const i = (name || '').lastIndexOf('.')
  return i > 0 ? name.slice(i + 1).toLowerCase() : ''
}

const TEXT_EXT = new Set(['txt', 'log', 'md', 'markdown', 'csv', 'tsv', 'json', 'jsonl', 'ndjson', 'yaml', 'yml', 'xml', 'toml', 'ini', 'conf', 'env', 'diff', 'patch', 'sh', 'py', 'js', 'ts', 'tsx', 'jsx', 'go', 'rs', 'java', 'kt', 'swift', 'c', 'h', 'cpp', 'css', 'html', 'htm', 'svg', 'sql'])
const TEXT_MIME = new Set(['application/json', 'application/x-ndjson', 'application/yaml', 'application/xml', 'application/toml', 'image/svg+xml'])

// isText：能在查看器里直接看内容的文本文件（只当纯文字显示，不执行）
export function isText(f: { name: string; mime: string }) {
  if (isMedia(f.mime)) return false
  const m = base(f.mime)
  return m.startsWith('text/') || TEXT_MIME.has(m) || m.endsWith('+json') || TEXT_EXT.has(ext(f.name))
}

// viewable：能进统一看图（R-195）的附件：图片、录屏、文本
export const viewable = (f: { name: string; mime: string }) => isMedia(f.mime) || isText(f)

export type FileKind = 'json' | 'table' | 'code' | 'text' | 'archive' | 'pdf' | 'image' | 'audio' | 'video' | 'file'

// kindOf：文件块用哪个图标
export function kindOf(f: { name: string; mime: string }): FileKind {
  const m = base(f.mime)
  const e = ext(f.name)
  if (m === 'application/json' || m === 'application/x-ndjson' || ['json', 'jsonl', 'ndjson'].includes(e)) return 'json'
  if (['csv', 'tsv', 'xls', 'xlsx', 'numbers'].includes(e) || m === 'text/csv') return 'table'
  if (['zip', 'gz', 'tgz', 'tar', 'rar', '7z', 'bz2', 'xz'].includes(e) || /zip|gzip|x-tar|compressed/.test(m)) return 'archive'
  if (m === 'application/pdf' || e === 'pdf') return 'pdf'
  if (m.startsWith('audio/')) return 'audio'
  if (m.startsWith('video/')) return 'video'
  if (m.startsWith('image/')) return 'image'
  if (['sh', 'py', 'js', 'ts', 'tsx', 'jsx', 'go', 'rs', 'java', 'kt', 'swift', 'c', 'h', 'cpp', 'css', 'html', 'htm', 'xml', 'yaml', 'yml', 'toml', 'sql', 'diff', 'patch'].includes(e)) return 'code'
  if (isText(f)) return 'text'
  return 'file'
}

// typeLabel：文件块上的类型小字，如 JSON、ZIP；没有扩展名时按类型
export function typeLabel(f: { name: string; mime: string }) {
  const e = ext(f.name)
  if (e && e.length <= 8) return e.toUpperCase()
  const m = base(f.mime)
  if (!m || m === 'application/octet-stream') return ''
  return (m.split('/')[1] || m).replace(/^x-/, '').toUpperCase()
}

export function fmtSize(n: number) {
  if (!(n > 0)) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(n < 10 * 1024 ? 1 : 0)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(n < 10 * 1024 * 1024 ? 1 : 0)} MB`
  return `${(n / 1024 / 1024 / 1024).toFixed(n < 10 * 1024 * 1024 * 1024 ? 1 : 0)} GB`
}

// limitFor：浏览器里按类型选上传上限（MB），没拿到设置时交给 Hub 检查
export function limitFor(type: string, limits?: { upload_image_mb?: number; upload_video_mb?: number; upload_file_mb?: number } | null) {
  if (!limits) return { kind: isVideo(type) ? 'video' : isImage(type) ? 'image' : 'file', mb: 0 }
  if (isVideo(type)) return { kind: 'video', mb: limits.upload_video_mb ?? 0 }
  if (isImage(type)) return { kind: 'image', mb: limits.upload_image_mb ?? 0 }
  return { kind: 'file', mb: limits.upload_file_mb ?? 0 }
}

// previewText：文本预览只看前若干行；JSON 整段能解析时排版后再截
export const PREVIEW_BYTES = 256 * 1024
export const PREVIEW_LINES = 2000
export function previewText(raw: string, f: { name: string; mime: string }, truncatedBytes: boolean) {
  let text = raw
  if (!truncatedBytes && kindOf(f) === 'json' && ext(f.name) !== 'jsonl' && ext(f.name) !== 'ndjson') {
    try {
      text = JSON.stringify(JSON.parse(raw), null, 2)
    } catch {
      /* 不是完整 JSON：原样显示 */
    }
  }
  const lines = text.split('\n')
  const more = truncatedBytes || lines.length > PREVIEW_LINES
  return { text: lines.slice(0, PREVIEW_LINES).join('\n'), lines: Math.min(lines.length, PREVIEW_LINES), more }
}

// ---------- 统一查看器（R-585）：按类型分派渲染，纯函数在这里，界面在 ui/fileview.tsx ----------

// ViewKind：查看器用哪种面板显示。markdown 用 Md；code / text 显示文字（code 着色）；csv 表格；pdf 用 pdf.js；
// html 默认显示源码，另可在隔离环境打开；svg 只当图片显示；other 显示文件信息与下载。
export type ViewKind = 'image' | 'video' | 'audio' | 'svg' | 'markdown' | 'csv' | 'pdf' | 'html' | 'code' | 'text' | 'other'

const MD_EXT = new Set(['md', 'markdown', 'mdown', 'mkd'])
const HTML_EXT = new Set(['html', 'htm', 'xhtml'])
const AUDIO_EXT = new Set(['mp3', 'wav', 'ogg', 'oga', 'm4a', 'aac', 'flac', 'opus'])

// LANG：扩展名 → 着色用的语言名（lowlight / highlight.js 的名字）；不在表里的文本按纯文字显示
const LANG: Record<string, string> = {
  js: 'javascript', mjs: 'javascript', cjs: 'javascript', jsx: 'javascript',
  ts: 'typescript', tsx: 'typescript', mts: 'typescript', cts: 'typescript',
  json: 'json', jsonl: 'json', ndjson: 'json',
  go: 'go', py: 'python', rs: 'rust', java: 'java', kt: 'kotlin', kts: 'kotlin', swift: 'swift',
  c: 'c', h: 'c', cpp: 'cpp', cc: 'cpp', hpp: 'cpp', cs: 'csharp',
  sh: 'bash', bash: 'bash', zsh: 'bash', ps1: 'powershell',
  css: 'css', scss: 'scss', less: 'less', html: 'xml', htm: 'xml', xhtml: 'xml', xml: 'xml', svg: 'xml', vue: 'xml',
  yaml: 'yaml', yml: 'yaml', toml: 'ini', ini: 'ini', conf: 'ini', env: 'ini',
  sql: 'sql', diff: 'diff', patch: 'diff', md: 'markdown', markdown: 'markdown',
  rb: 'ruby', php: 'php', lua: 'lua', dockerfile: 'dockerfile', makefile: 'makefile', mk: 'makefile',
}
// CODE_EXT 之外再认几种代码扩展名（kindOf 里没有、但查看器能着色的）
const MORE_CODE = new Set(Object.keys(LANG))

// viewKind：附件在查看器里用哪种面板。先看扩展名（Agent 上传的文件 MIME 常是 octet-stream），再看 MIME。
export function viewKind(f: { name: string; mime: string }): ViewKind {
  const m = base(f.mime)
  const e = ext(f.name)
  if (isImage(m)) return 'image'
  if (isVideo(m)) return 'video'
  if (m === 'image/svg+xml' || e === 'svg') return 'svg'
  if (m === 'application/pdf' || e === 'pdf') return 'pdf'
  if (MD_EXT.has(e) || m === 'text/markdown' || m === 'text/x-markdown') return 'markdown'
  if (e === 'csv' || e === 'tsv' || m === 'text/csv' || m === 'text/tab-separated-values') return 'csv'
  if (HTML_EXT.has(e) || m === 'text/html' || m === 'application/xhtml+xml') return 'html'
  if (m.startsWith('audio/') || AUDIO_EXT.has(e)) return 'audio'
  if (m.startsWith('image/') || m.startsWith('video/')) return 'other' // 其它图片、录屏格式浏览器未必能放
  if (langOf(f.name)) return 'code'
  if (isText(f)) return 'text'
  return 'other'
}

// langOf：着色用的语言名；没有扩展名的 Dockerfile、Makefile 按文件名认
export function langOf(name: string): string {
  const e = ext(name)
  if (e && MORE_CODE.has(e)) return LANG[e]
  const n = (name || '').toLowerCase()
  if (n === 'dockerfile' || n.startsWith('dockerfile.')) return 'dockerfile'
  if (n === 'makefile' || n === 'gnumakefile') return 'makefile'
  return ''
}

// isolatable：能「在隔离环境打开」的文件（只有 HTML）
export const isolatable = (f: { name: string; mime: string }) => viewKind(f) === 'html'

// 读取上限：文本类最多取这么多字节（大文件只看开头）；文字最多显示这么多行；超过这么多字节不着色（着色太慢）
export const VIEW_BYTES = 2 * 1024 * 1024
export const VIEW_LINES = 5000
export const HIGHLIGHT_BYTES = 512 * 1024
export const CSV_ROWS = 1000

// utf8Tail：末尾被截断的 UTF-8 多字节字符有几个字节（截取一段文件时最后一个字可能只取到一半）
export function utf8Tail(b: Uint8Array): number {
  const n = b.length
  for (let i = 1; i <= Math.min(3, n); i++) {
    const c = b[n - i]
    if ((c & 0xc0) === 0x80) continue // 后续字节，往前找首字节
    const need = c >= 0xf0 ? 4 : c >= 0xe0 ? 3 : c >= 0xc0 ? 2 : 1
    return need > i ? i : 0
  }
  return 0
}

export type Decoded = { text: string; encoding: 'UTF-8' | 'GB18030' | 'UTF-16LE' | 'UTF-16BE' }

// decodeText：先认 BOM；没有 BOM 时按 UTF-8 严格解码，解不了改 GB18030（兼容 GBK、GB2312）。
// cut：这段是从文件开头截取的，末尾半个字不算解码失败。
export function decodeText(b: Uint8Array, cut = false): Decoded {
  if (b.length >= 3 && b[0] === 0xef && b[1] === 0xbb && b[2] === 0xbf) return { text: new TextDecoder('utf-8').decode(b.subarray(3)), encoding: 'UTF-8' }
  if (b.length >= 2 && b[0] === 0xff && b[1] === 0xfe) return { text: new TextDecoder('utf-16le').decode(b.subarray(2)), encoding: 'UTF-16LE' }
  if (b.length >= 2 && b[0] === 0xfe && b[1] === 0xff) return { text: new TextDecoder('utf-16be').decode(b.subarray(2)), encoding: 'UTF-16BE' }
  const body = cut ? b.subarray(0, b.length - utf8Tail(b)) : b
  try {
    return { text: new TextDecoder('utf-8', { fatal: true }).decode(body), encoding: 'UTF-8' }
  } catch {
    try {
      return { text: new TextDecoder('gb18030').decode(b), encoding: 'GB18030' }
    } catch {
      return { text: new TextDecoder('utf-8').decode(b), encoding: 'UTF-8' }
    }
  }
}

// clipLines：最多保留 max 行；cut 为真（字节截断过）时丢掉最后不完整的一行
export function clipLines(text: string, max = VIEW_LINES, cut = false) {
  let s = cut ? text.replace(/[^\n]*$/, '') : text
  if (s.endsWith('\n')) s = s.slice(0, -1)
  const lines = s.split('\n')
  return { text: lines.slice(0, max).join('\n'), lines: Math.min(lines.length, max), more: cut || lines.length > max }
}

// csvDelim：TSV 用制表符；CSV 一般是逗号，首行分号比逗号多时按分号（欧洲地区导出的表）
export function csvDelim(name: string, text: string): string {
  if (ext(name) === 'tsv') return '\t'
  const nl = text.indexOf('\n')
  const first = nl < 0 ? text : text.slice(0, nl)
  const n = (c: string) => first.split(c).length - 1
  if (n('\t') > n(',') && n('\t') > n(';')) return '\t'
  return n(';') > n(',') ? ';' : ','
}

// parseCSV：按 RFC 4180 拆行列（引号里可以有分隔符、换行，两个引号表示一个引号）；最多 maxRows 行，more 表示还有
export function parseCSV(text: string, delim = ',', maxRows = CSV_ROWS + 1): { rows: string[][]; more: boolean } {
  const rows: string[][] = []
  let row: string[] = []
  let cell = ''
  let q = false
  let i = 0
  const s = text.charCodeAt(0) === 0xfeff ? text.slice(1) : text
  const push = () => {
    row.push(cell)
    cell = ''
  }
  for (; i < s.length; i++) {
    const c = s[i]
    if (q) {
      if (c === '"') {
        if (s[i + 1] === '"') {
          cell += '"'
          i++
        } else q = false
      } else cell += c
      continue
    }
    if (c === '"' && cell === '') q = true
    else if (c === delim) push()
    else if (c === '\n' || c === '\r') {
      if (c === '\r' && s[i + 1] === '\n') i++
      push()
      rows.push(row)
      row = []
      if (rows.length >= maxRows) return { rows, more: i + 1 < s.length }
    } else cell += c
  }
  if (cell !== '' || row.length) {
    push()
    rows.push(row)
  }
  return { rows, more: false }
}
