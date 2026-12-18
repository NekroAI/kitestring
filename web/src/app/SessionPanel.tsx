import { useSessionDetail } from '../api/queries'
import { t } from '../i18n'
import { Panel } from '../ui/overlay'
import { PeekScope, RefPeek, usePeek } from './peek'
import { sessionTitle } from './SessionCard'
import { SessionDetailBody } from './SessionDetail'

// 会话详情抽屉（?s=<会话键>，R-905 §6）：
// 复用唯一的 SessionDetailBody，移除聊天记录、输入框与 turns 轮询，提供「进入会话」直达完整工作区。
export function SessionPanel({ sessionKey, onClose }: { sessionKey: string | null; onClose: () => void }) {
  const q = useSessionDetail(sessionKey)
  const s = q.data?.session
  const peek = usePeek(null, sessionKey)
  const aside = peek.stack.length && sessionKey ? <RefPeek peek={peek} from={`s:${sessionKey}`} /> : undefined

  return (
    <PeekScope peek={peek}>
      <Panel open={!!sessionKey} aside={aside} onAsideClose={peek.close} onClose={onClose} bare title={s ? sessionTitle(s) : t.turns.info}>
        {sessionKey ? (
          <div className="flex min-h-0 flex-1 flex-col overflow-hidden" data-session-panel="">
            <SessionDetailBody sessionKey={sessionKey} showEnterSession showBack onClose={onClose} />
          </div>
        ) : null}
      </Panel>
    </PeekScope>
  )
}
