// noAutofill：全站输入框默认关掉浏览器自动填充（R-634）。
// Safari 会按标签和占位文字里的「地址」「联系人」等字眼猜成住址、联系人并弹建议，Chrome 会弹已存的地址和密码，
// 所以除了 autoComplete=off，还带上密码管理器扩展（1Password、LastPass、Bitwarden）的忽略标记，写法与 secretInputProps（R-327）一致。
// 真正需要填充的框（登录密码等）在组件上显式写 autoComplete，写在展开之后覆盖这里的值。
export const noAutofill = {
  autoComplete: 'off',
  'data-1p-ignore': '',
  'data-lpignore': 'true',
  'data-bwignore': '',
  'data-form-type': 'other',
} as const
