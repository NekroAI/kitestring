// pdf.js 的 CMap（R-585）：中文 PDF 里没嵌入的字体要靠它们认字。构建时原样放进 dist/assets/pdfjs-<版本>/cmaps/（随 ks 一起发布，不走 CDN），
// 开发时由开发服务器直接给。目录名带版本号，静态文件按长期缓存返回也不会取到旧的。网页里的地址见 src/ui/pdf.ts。
import { readdirSync, readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { dirname, join } from 'node:path'

const pdfjsDir = dirname(createRequire(import.meta.url).resolve('pdfjs-dist/package.json'))
export const pdfjsVersion = JSON.parse(readFileSync(join(pdfjsDir, 'package.json'), 'utf8')).version
const cmapPath = `assets/pdfjs-${pdfjsVersion}/cmaps/`

export function pdfjsCmaps() {
  const dir = join(pdfjsDir, 'cmaps')
  return {
    name: 'ks-pdfjs-cmaps',
    configureServer(server) {
      server.middlewares.use('/' + cmapPath, (req, res, next) => {
        const name = (req.url || '').replace(/^\//, '').split('?')[0]
        if (!/^[\w.-]+\.bcmap$/.test(name)) return next()
        try {
          res.setHeader('Content-Type', 'application/octet-stream')
          res.end(readFileSync(join(dir, name)))
        } catch {
          next()
        }
      })
    },
    generateBundle() {
      for (const f of readdirSync(dir)) if (f.endsWith('.bcmap')) this.emitFile({ type: 'asset', fileName: cmapPath + f, source: readFileSync(join(dir, f)) })
    },
  }
}
