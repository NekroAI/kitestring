// 代码着色（R-585）：查看器打开代码文件时才加载（import('./highlight')），不进首屏包。
// lowlight（highlight.js 的语法、输出语法树）着色后直接转成 React 元素，不拼 HTML、不用 innerHTML。
import { common, createLowlight } from 'lowlight'
import { toJsxRuntime } from 'hast-util-to-jsx-runtime'
import { Fragment, jsx, jsxs } from 'react/jsx-runtime'
import type { ReactNode } from 'react'

const low = createLowlight(common)

// highlight：按语言着色，返回 React 节点；语言没有收录时返回 null（按纯文字显示）
export function highlight(code: string, lang: string): ReactNode | null {
  if (!lang || !low.registered(lang)) return null
  try {
    return toJsxRuntime(low.highlight(lang, code), { Fragment, jsx, jsxs })
  } catch {
    return null
  }
}
