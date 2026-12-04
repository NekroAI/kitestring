import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { pdfjsCmaps, pdfjsVersion } from './scripts/pdfjs-cmaps.mjs'

// 开发时把 /api（含 SSE）代理到本机 Hub。
export default defineConfig({
  plugins: [react(), tailwindcss(), pdfjsCmaps()],
  define: { __PDFJS_VERSION__: JSON.stringify(pdfjsVersion) },
  server: {
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:17310',
        changeOrigin: false,
      },
    },
  },
  // 加速地址（R-369）：脚本、样式里引用的其它文件（按需加载的块、字体、图片）用相对地址，跟着入口脚本从同一个地址加载；
  // index.html 里的仍是 /assets/ 绝对地址，由 Hub 改写。
  experimental: {
    renderBuiltUrl(_file, { hostType }) {
      return hostType === 'html' ? undefined : { relative: true }
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    rollupOptions: {
      output: {
        // 依赖拆成几个稳定的块，前端更新时浏览器可以复用缓存。
        // 只有首屏静态引用到的依赖才进这些块；按需 import() 的（如 mermaid，约 1 MB）留给 Rollup 自己拆，用到时才加载。
        manualChunks: (id, { getModuleInfo }) => {
          if (!id.includes('node_modules')) return undefined
          const seen = new Set<string>()
          const eager = (m: string): boolean => {
            if (seen.has(m)) return false
            seen.add(m)
            const info = getModuleInfo(m)
            return !!info && (info.isEntry || info.importers.some(eager))
          }
          if (!eager(id)) return undefined
          if (/react-dom|react-router|scheduler|\/react\//.test(id)) return 'react'
          if (/motion|framer/.test(id)) return 'motion'
          if (/radix|sonner|lucide/.test(id)) return 'ui'
          return 'vendor'
        },
      },
    },
  },
})
