import { Component, createContext, type ContextType, type ErrorInfo, type ReactNode } from 'react'
import { AlertTriangle } from 'lucide-react'
import { t } from '../i18n'
import { cx } from '../lib/util'
import { Button } from './base'

// Crash：错误边界（R-712）。一块界面渲染出错时只换掉这一块，显示可恢复的提示，不让整页白屏。
// resetKey 变了（切到下一件、换了页面）自动重新渲染；「重试」就地重来，「刷新页面」兜底，传了 onClose 时多一个「关闭」。
// whole：整页级兜底，标题写「页面无法显示」，铺满一屏。

// CrashClose：所在抽屉的关闭动作（Panel 提供）。抽屉里逐页的边界没传 onClose 时，提示里的「关闭」用它
export const CrashClose = createContext<(() => void) | undefined>(undefined)

type Props = { children: ReactNode; resetKey?: unknown; onClose?: () => void; whole?: boolean; className?: string }
type State = { error: unknown; key: unknown }

export class Crash extends Component<Props, State> {
  static contextType = CrashClose
  declare context: ContextType<typeof CrashClose>
  state: State = { error: null, key: this.props.resetKey }

  static getDerivedStateFromError(error: unknown): Partial<State> {
    return { error: error ?? new Error('unknown') }
  }

  static getDerivedStateFromProps(p: Props, s: State): Partial<State> | null {
    return p.resetKey !== s.key ? { error: null, key: p.resetKey } : null
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    console.error('[crash]', error, info.componentStack)
  }

  render() {
    if (!this.state.error) return this.props.children
    const { whole, className } = this.props
    const onClose = this.props.onClose ?? this.context
    return (
      <div role="alert" className={cx('flex min-h-0 flex-1 items-start justify-center p-5', whole && 'min-h-dvh items-center', className)}>
        <div className="flex max-w-md items-start gap-3 rounded-2xl border border-danger/30 bg-surface p-4">
          <AlertTriangle className="mt-0.5 size-5 shrink-0 text-danger" />
          <div className="min-w-0 flex-1">
            <div className="text-sm font-medium text-fg">{whole ? t.crash.wholeTitle : t.crash.title}</div>
            <div className="mt-0.5 text-sm text-fg-3">{t.crash.hint}</div>
            <div className="mt-3 flex flex-wrap gap-2">
              <Button size="sm" variant="primary" onClick={() => this.setState({ error: null })}>
                {t.common.retry}
              </Button>
              <Button size="sm" onClick={() => window.location.reload()}>
                {t.crash.reload}
              </Button>
              {onClose && (
                <Button size="sm" variant="ghost" onClick={onClose}>
                  {t.common.close}
                </Button>
              )}
            </div>
          </div>
        </div>
      </div>
    )
  }
}
