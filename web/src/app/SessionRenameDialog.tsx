import { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import type { Session } from '../api/client'
import { t } from '../i18n'
import { baseSessionName, isAutoDefaultSessionName } from '../lib/workspace'
import { Button, Input } from '../ui/base'
import { Modal } from '../ui/overlay'
import { useActions, useBusy } from './actions'

const EVENT_NAME = 'ks:session-rename'

// openSessionRename：在工作台、会话列表、顶栏或详情任意入口唤起重命名弹窗。
export function openSessionRename(session: Session) {
  window.dispatchEvent(new CustomEvent<Session>(EVENT_NAME, { detail: session }))
}

export function SessionRenameHost() {
  const [target, setTarget] = useState<Session | null>(null)
  const [value, setValue] = useState('')
  const inputRef = useRef<HTMLInputElement>(null)
  const { renameSession } = useActions()
  const [saving, wrapSave] = useBusy()

  useEffect(() => {
    const onOpen = (e: Event) => {
      const s = (e as CustomEvent<Session>).detail
      if (!s?.key) return
      setTarget(s)
      const isAuto = isAutoDefaultSessionName(s)
      setValue(s.name_custom || (!isAuto && s.name?.trim()) ? s.name.trim() : baseSessionName(s))
    }
    window.addEventListener(EVENT_NAME, onOpen)
    return () => window.removeEventListener(EVENT_NAME, onOpen)
  }, [])

  useEffect(() => {
    if (!target) return
    const id = window.setTimeout(() => {
      inputRef.current?.focus()
      inputRef.current?.select()
    }, 30)
    return () => window.clearTimeout(id)
  }, [target])

  const close = () => {
    if (!saving) setTarget(null)
  }

  const trimmed = value.trim()
  const hasCustom = !!target && (!!target.name_custom || (!!target.name?.trim() && !isAutoDefaultSessionName(target)))

  const handleSubmit = async (e?: React.FormEvent) => {
    e?.preventDefault()
    if (!target || !trimmed || saving) return
    const res = await wrapSave(() => renameSession(target.key, { name: trimmed }))
    if (res) {
      toast.success(t.ws.renamedToast)
      setTarget(null)
    }
  }

  const handleReset = async () => {
    if (!target || saving) return
    const res = await wrapSave(() => renameSession(target.key, { reset: true }))
    if (res) {
      toast.success(t.ws.renameResetToast)
      setTarget(null)
    }
  }

  return (
    <Modal
      open={!!target}
      onClose={close}
      title={t.ws.renameTitle}
      description={target?.name ? t.ws.renameHandleHint(target.name) : undefined}
      footer={
        <>
          {hasCustom && (
            <Button variant="ghost" disabled={saving} onClick={() => void handleReset()} className="mr-auto">
              {t.ws.renameReset}
            </Button>
          )}
          <Button variant="ghost" disabled={saving} onClick={close}>
            {t.common.cancel}
          </Button>
          <Button variant="primary" disabled={!trimmed || saving} onClick={() => void handleSubmit()}>
            {t.common.save}
          </Button>
        </>
      }
    >
      <form onSubmit={(e) => void handleSubmit(e)} className="space-y-2">
        <Input
          ref={inputRef}
          data-session-rename-input=""
          value={value}
          maxLength={20}
          placeholder={t.ws.renamePlaceholder}
          onChange={(e) => setValue(e.target.value)}
        />
        <p className="text-[12px] leading-relaxed text-fg-3">{t.ws.renameHint}</p>
      </form>
    </Modal>
  )
}
