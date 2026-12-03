import { X } from 'lucide-react'
import { ApiError } from '../api/client'
import { useDecision, useRequirements } from '../api/queries'
import { t } from '../i18n'
import { titleOf } from '../lib/waiting'
import { Button, ErrorState, Skeleton } from '../ui/base'
import { Panel } from '../ui/overlay'
import { RefChip } from '../ui/refmark'
import { DecisionPeek } from './DecisionCard'
import { useGoBack, useOpenAsk } from './nav'
import { PeekScope, RefPeek, usePeek } from './peek'
import { BackButton } from './reqDrawer'
import { ProjectMark, ScopeJump } from './scopeJump'

// DecisionPanel：历史决策详情抽屉（?d=D-x，R-432）。
// 遵循设计原则第 2 条，统一走右侧抽屉并共用左边引用预览纸（RefPeek）。
export function DecisionPanel({ code, onClose }: { code: string | null; onClose: () => void }) {
  const q = useDecision(code)
  const reqs = useRequirements()
  const openAsk = useOpenAsk()
  const d = q.data
  const mainCode = d?.code ?? code
  const peek = usePeek(mainCode, code)
  const goBack = useGoBack()
  const aside = peek.stack.length && mainCode ? <RefPeek peek={peek} from={`d:${mainCode}`} mainLabel={mainCode} /> : undefined

  const onAnswer =
    d && d.status === 'pending'
      ? () => {
          const req = d.requirement_code ? (reqs.data ?? []).find((x) => x.code === d.requirement_code) : undefined
          openAsk(req?.status === 'review' ? `r:${req.code}` : `d:${d.code}`)
        }
      : undefined

  return (
    <PeekScope peek={peek}>
      <Panel
        open={!!code}
        onClose={onClose}
        wide
        bare
        aside={aside}
        onAsideClose={peek.close}
        title={d ? `${d.code} ${titleOf(d)}` : (code ?? t.ask.kind.decide)}
      >
        <div className="flex shrink-0 items-center gap-2 px-4 pt-3.5 pb-1.5 sm:px-5">
          {goBack && <BackButton back={goBack} />}
          {mainCode && <RefChip code={mainCode} status={d?.status} link={false} />}
          {/* 所属项目（R-510）：来源行已写项目名时（有提问的会话）只给切换 */}
          {d && (d.session_key ? <ScopeJump projectId={d.project_id} /> : <ProjectMark projectId={d.project_id} projectName={d.project_name} className="text-xs" />)}
          <span className="flex-1" />
          <Button size="icon-sm" variant="ghost" aria-label={t.common.close} onClick={onClose}>
            <X className="size-4" />
          </Button>
        </div>

        {q.isError && q.error instanceof ApiError && q.error.status === 404 ? (
          <p className="px-5 py-6 text-sm text-fg-3">{t.peek.missing}</p>
        ) : q.isError ? (
          <div className="p-5">
            <ErrorState error={q.error} onRetry={() => q.refetch()} />
          </div>
        ) : !d ? (
          <div aria-hidden className="space-y-3.5 px-4 pt-3 pb-6 sm:px-5">
            <div className="flex items-center gap-2">
              <Skeleton className="h-5 w-16 rounded-full" />
              <Skeleton className="h-5 w-28 rounded-md" />
            </div>
            <Skeleton className="h-6 w-4/5" />
            <Skeleton className="h-4 w-full" />
            <Skeleton className="h-4 w-3/4" />
            <Skeleton className="mt-4 h-24 w-full rounded-xl" />
          </div>
        ) : (
          <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 pt-2 pb-6 sm:px-5">
            <DecisionPeek d={d} inDrawer onAnswer={onAnswer} />
          </div>
        )}
      </Panel>
    </PeekScope>
  )
}
