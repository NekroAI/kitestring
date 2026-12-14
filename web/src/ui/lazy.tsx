import { Component, createContext, useContext, useEffect, useState, type ComponentType, type ReactNode } from 'react'
import { t } from '../i18n'
import { extractChunkUrl as extractChunkUrlBase, withRetryParam } from '../lib/chunkUrl'
import { Button, CardSkeleton } from './base'

// 路由与重型面板按需加载 + 真可恢复重试边界（Mobile V2 第二阶段，第 3.7 节）：
// - 不使用会永久缓存 rejection 的 React.lazy；
// - 失败重试时自动为生产 chunk URL 附加递增 ?retry=N，绕过浏览器 ESM Module Map 的负缓存，
//   在网络恢复后发出真正的新网络请求并原地恢复组件，绝不静默整页刷新丢草稿；
// - 自动静默重试最多 1 次，避免无限重试；若服务端发版导致旧 chunk 404/410 永久失效，提供明确的刷新入口。

type BoundaryCtxValue = {
  retryEpoch: number
  triggerRetry: () => void
  reportError: (error: unknown, stale?: boolean) => void
}

const BoundaryCtx = createContext<BoundaryCtxValue | null>(null)

export function extractChunkUrl(loader: () => Promise<unknown>, baseUrl: string = import.meta.url): string | null {
  return extractChunkUrlBase(loader, baseUrl)
}
export { withRetryParam }

async function probeStaleChunk(url: string): Promise<boolean> {
  try {
    const res = await fetch(url, { method: 'HEAD', cache: 'no-store' })
    return res.status === 404 || res.status === 410
  } catch {
    return false
  }
}

async function loadModuleWithRetry<M>(
  loader: () => Promise<M>,
  chunkUrl: string | null,
  attempt: number,
): Promise<M> {
  if (attempt > 0 && chunkUrl) {
    const retryUrl = withRetryParam(chunkUrl, attempt)
    return (await import(/* @vite-ignore */ retryUrl)) as M
  }
  return await loader()
}

type LoaderState<T> =
  | { status: 'idle' }
  | { status: 'loading'; promise: Promise<T> }
  | { status: 'ready'; Comp: T }
  | { status: 'error'; error: unknown; stale: boolean; attempt: number }

// lazyNamed：按需加载默认导出或命名导出；支持点击重试后真正重新拉取模块并恢复渲染
export function lazyNamed<M extends Record<string, any>, T extends ComponentType<any> = M extends { default: infer D } ? (D extends ComponentType<any> ? D : ComponentType<any>) : ComponentType<any>>(
  loader: () => Promise<M>,
  pick?: (mod: M) => T,
  opts?: { fallback?: ReactNode },
): ComponentType<React.ComponentProps<T>> {
  const chunkUrl = extractChunkUrl(loader)
  const resolveComp = (mod: M): T => {
    const comp = pick ? pick(mod) : (mod.default as T)
    if (!comp) throw new Error('Loaded module missing target component')
    return comp
  }

  let cache: LoaderState<T> = { status: 'idle' }
  let seqAttempt = 0
  const waiters = new Set<() => void>()
  const notify = () => waiters.forEach((fn) => fn())

  const startLoad = (manualRetry: boolean) => {
    if (cache.status === 'ready' || cache.status === 'loading') return
    const attempt = manualRetry ? ++seqAttempt : seqAttempt
    const run = async (): Promise<T> => {
      try {
        const mod = await loadModuleWithRetry(loader, chunkUrl, attempt)
        const Comp = resolveComp(mod)
        cache = { status: 'ready', Comp }
        notify()
        return Comp
      } catch (firstErr) {
        // 首次冷加载允许静默自动重试一次（带 ?retry=1 避开 ESM 负缓存），手动重试不再额外翻倍
        if (!manualRetry && attempt === 0) {
          await new Promise((r) => window.setTimeout(r, 350))
          const autoAttempt = ++seqAttempt
          try {
            const mod = await loadModuleWithRetry(loader, chunkUrl, autoAttempt)
            const Comp = resolveComp(mod)
            cache = { status: 'ready', Comp }
            notify()
            return Comp
          } catch (secondErr) {
            const stale = chunkUrl ? await probeStaleChunk(chunkUrl) : false
            cache = { status: 'error', error: secondErr, stale, attempt: autoAttempt }
            notify()
            throw secondErr
          }
        }
        const stale = chunkUrl ? await probeStaleChunk(chunkUrl) : false
        cache = { status: 'error', error: firstErr, stale, attempt }
        notify()
        throw firstErr
      }
    }
    const promise = run().catch(() => undefined as unknown as T)
    cache = { status: 'loading', promise }
    notify()
  }

  function RecoverableLazy(props: React.ComponentProps<T>) {
    const boundary = useContext(BoundaryCtx)
    const [, setTick] = useState(0)
    const lastEpoch = useState(() => ({ v: boundary?.retryEpoch ?? 0 }))[0]

    useEffect(() => {
      const bump = () => setTick((n) => n + 1)
      waiters.add(bump)
      return () => {
        waiters.delete(bump)
      }
    }, [])

    // 边界点击「重试」时，若当前模块处于错误态则立即发起新一轮真实网络请求
    const curEpoch = boundary?.retryEpoch ?? 0
    useEffect(() => {
      if (curEpoch !== lastEpoch.v) {
        lastEpoch.v = curEpoch
        if (cache.status === 'error') startLoad(true)
      }
    }, [curEpoch, lastEpoch])

    useEffect(() => {
      if (cache.status === 'idle') startLoad(false)
    }, [])

    if (cache.status === 'ready') {
      const Comp = cache.Comp
      return <Comp {...props} />
    }

    if (cache.status === 'error') {
      const stale = cache.stale
      return (
        <ChunkErrorCard
          stale={stale}
          onRetry={() => {
            if (boundary) boundary.triggerRetry()
            else startLoad(true)
          }}
        />
      )
    }

    return opts && 'fallback' in opts ? <>{opts.fallback}</> : <RouteFallback />
  }

  return RecoverableLazy
}

function ChunkErrorCard({ stale, onRetry }: { stale?: boolean; onRetry: () => void }) {
  return (
    <div role="alert" data-chunk-error={stale ? 'stale' : 'network'} className="mx-auto flex max-w-md flex-col items-center gap-3 px-4 py-16 text-center">
      <div className="font-display text-[17px] font-semibold text-fg">{t.crash.title}</div>
      <p className="text-[13px] leading-relaxed text-fg-3">{t.crash.hint}</p>
      <div className="mt-1 flex items-center gap-2">
        {!stale && (
          <Button size="sm" variant="primary" onClick={onRetry}>
            {t.common.retry}
          </Button>
        )}
        <Button size="sm" variant={stale ? 'primary' : 'secondary'} onClick={() => window.location.reload()}>
          {t.crash.reload}
        </Button>
      </div>
    </div>
  )
}

type BoundaryState = { error: unknown; stale: boolean; retryEpoch: number }

class ChunkBoundary extends Component<{ resetKey: string; children: ReactNode }, BoundaryState> {
  state: BoundaryState = { error: null, stale: false, retryEpoch: 0 }

  static getDerivedStateFromError(error: unknown): Partial<BoundaryState> {
    return { error }
  }

  componentDidUpdate(prev: { resetKey: string }) {
    if (this.state.error && prev.resetKey !== this.props.resetKey) {
      this.setState({ error: null, stale: false })
    }
  }

  triggerRetry = () => {
    this.setState((s) => ({ error: null, stale: false, retryEpoch: s.retryEpoch + 1 }))
  }

  reportError = (error: unknown, stale = false) => {
    this.setState({ error, stale })
  }

  render() {
    const ctx: BoundaryCtxValue = {
      retryEpoch: this.state.retryEpoch,
      triggerRetry: this.triggerRetry,
      reportError: this.reportError,
    }
    return (
      <BoundaryCtx.Provider value={ctx}>
        {this.state.error ? <ChunkErrorCard stale={this.state.stale} onRetry={this.triggerRetry} /> : this.props.children}
      </BoundaryCtx.Provider>
    )
  }
}

export function RouteSuspense({ resetKey, children }: { resetKey: string; children: ReactNode }) {
  return <ChunkBoundary resetKey={resetKey}>{children}</ChunkBoundary>
}

function RouteFallback() {
  return (
    <div className="mx-auto max-w-3xl py-4">
      <CardSkeleton rows={2} />
    </div>
  )
}
