import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useState } from 'react'
import { toast } from 'sonner'
import { api, errMsg, unwrap, type Device, type NotifyConfig, type ReqFields } from '../api/client'
import { replaceDevice, type DeviceToolPatch } from '../lib/autoSession'
import { qk, refreshTopics } from '../api/queries'
import { t } from '../i18n'
import { dismissNotifications, schedulePushSync } from '../lib/push'

const fail = t.fail // 每个写操作的中文说法，失败提示用（R-236）
import { uploadsBusy } from '../ui/attach'

const planKeys = ['plans', 'requirements', 'decisions', 'sessions']

// PlanBody：新建 / 编辑计划。stages 里的需求用 ref（已有）或 title（新建）。
export type PlanBody = {
  title: string
  goal?: string
  project_id?: string
  owner_session?: string
  stages?: { id?: string; title: string; requirements: { ref?: string; title?: string }[] }[]
}

// 所有写操作集中在这里：调用 API、失败时弹出错误、成功后立即刷新相关数据（SSE 也会推送，这里是为了更快）。

export function useActions() {
  const qc = useQueryClient()
  const refresh = useCallback((...keys: string[]) => refreshTopics(qc, keys), [qc])
  const syncDevice = useCallback(
    (dev: Device) => {
      qc.setQueryData<{ devices?: Device[] | null }>(qk.devices, (old) => (old ? { ...old, devices: replaceDevice(old.devices, dev) } : old))
      qc.setQueryData<{ devices?: Device[] | null }>(qk.sessions, (old) => (old ? { ...old, devices: replaceDevice(old.devices, dev) } : old))
    },
    [qc],
  )

  // what：这件事的中文说法（「关闭 D-964」），失败提示写成「关闭 D-964 未成功：原因。未做改动，可重试。」（R-236）
  const run = useCallback(async <T,>(fn: () => Promise<T>, keys: string[], what?: string): Promise<T | undefined> => {
    try {
      const r = await fn()
      refresh(...keys)
      return r
    } catch (e) {
      toast.error(errMsg(e, what), { duration: 8000 })
      return undefined
    }
  }, [refresh])
  // 带附件的发送：附件没传完就先不发，否则发出去的内容里少了它
  const send = useCallback(<T,>(fn: () => Promise<T>, keys: string[], what?: string) => {
    if (uploadsBusy()) {
      toast(t.attach.wait)
      return Promise.resolve(undefined)
    }
    return run(fn, keys, what)
  }, [run])

  return {
    answer: (answers: { ref: string; answer: string; files?: string[]; choices?: number[]; point_notes?: string[]; reject?: boolean; reason?: string; verdict?: 'approved' | 'rejected'; start_device?: string; start_tool?: string; perm_option?: string }[]) =>
      send(
        async () => {
          const r = await unwrap(api.POST('/api/decisions/answers', { body: { answers } }))
          const tags = [...answers.map((a) => a.ref), ...(r.decisions ?? []).map((d) => d.code)]
          void dismissNotifications(tags)
          schedulePushSync()
          return r
        },
        ['decisions', 'sessions', 'requirements'],
        fail.answer(answers.map((a) => a.ref)),
      ),
    reassign: (ref: string, sessionKey: string) =>
      run(() => unwrap(api.POST('/api/decisions/{ref}/reassign', { params: { path: { ref } }, body: { session_key: sessionKey } })), ['decisions', 'sessions'], fail.reassign(ref)),
    openGrant: (body: { project_id: string; session_key: string; expires_at: string; max_risk: 'low' | 'medium' }) =>
      run(() => unwrap(api.POST('/api/grants', { body })), ['grants', 'decisions'], fail.openGrant),
    // 暂时离开（R-210）
    startAway: (body: { expect_minutes: 30 | 120 | 480 | 0; scope: 'none' | 'low' | 'medium'; hold_push?: boolean }) =>
      run(() => unwrap(api.POST('/api/away', { body })), ['away', 'grants', 'decisions', 'morning'], fail.startAway),
    endAway: () => run(() => unwrap(api.POST('/api/away/end')), ['away', 'grants', 'decisions', 'morning'], fail.endAway),
    addArrangement: (body: { project_id: string; text: string; until?: string; reason?: string }) => run(() => unwrap(api.POST('/api/arrangements', { body })), ['arrangements'], fail.addArrange),
    revokeArrangement: (code: string) => run(() => unwrap(api.POST('/api/arrangements/{code}/revoke', { params: { path: { code } } })), ['arrangements'], fail.revokeArrange(code)),
    revokeGrant: (ref: string) => run(() => unwrap(api.POST('/api/grants/{ref}/revoke', { params: { path: { ref } } })), ['grants', 'decisions', 'morning'], fail.revokeGrant(ref)),
    overrideDecision: (ref: string, answer: string) =>
      send(
        async () => {
          const r = await unwrap(api.POST('/api/decisions/{ref}/override', { params: { path: { ref } }, body: { answer } }))
          void dismissNotifications([ref, r.code])
          return r
        },
        ['grants', 'decisions', 'requirements', 'sessions', 'morning'],
        fail.override(ref),
      ),
    withdrawRelease: (ref: string, reason = '') =>
      run(() => unwrap(api.POST('/api/requirements/{ref}/release/withdraw', { params: { path: { ref } }, body: { reason } })), ['requirements', 'sessions', 'decisions', 'plans', 'morning'], fail.withdraw(ref)),
    // 已放行的会话草稿标为已读（R-668、R-673）
    ackDraftNotice: (ref: string) => run(() => unwrap(api.POST('/api/requirements/{ref}/notice/ack', { params: { path: { ref } } })), ['requirements'], fail.ackNote(ref)),
    // 忽略工作台推进受阻告警：立即从当前列表移除并在本次受阻恢复前不再重复弹出
    dismissAlert: (id: string) =>
      run(
        async () => {
          const r = await unwrap(api.POST('/api/alerts/{id}/dismiss', { params: { path: { id } } }))
          qc.setQueryData<{ alerts?: { id: string }[] | null }>(qk.alerts, (old) =>
            old ? { ...old, alerts: (old.alerts ?? []).filter((x) => x.id !== id) } : old,
          )
          void dismissNotifications([`alert:${id}`])
          return r
        },
        ['alerts'],
        fail.dismissAlert,
      ),
    // 撤回按依据改的修改（R-593）：恢复改前的内容，通知改的会话
    withdrawEdit: (ref: string, code: string) =>
      run(() => unwrap(api.POST('/api/requirements/{ref}/edits/{code}/withdraw', { params: { path: { ref, code } } })), ['requirements', 'sessions', 'decisions', 'plans'], fail.withdrawEdit(code)),
    closeDecision: (ref: string, why: { reason?: string; replaced_by?: string } = {}) =>
      run(
        async () => {
          const r = await unwrap(api.POST('/api/decisions/{ref}/close', { params: { path: { ref } }, body: why }))
          void dismissNotifications([ref, r.code])
          return r
        },
        ['decisions', 'sessions', 'requirements'],
        fail.close(ref),
      ),
    review: (items: { ref: string; verdict: 'accept' | 'revise'; comment?: string; files?: string[] }[]) =>
      send(
        async () => {
          const r = await unwrap(api.POST('/api/reviews', { body: { items } }))
          const tags = [...items.map((i) => i.ref), ...(r.requirements ?? []).map((x) => x.code)]
          void dismissNotifications(tags)
          return r
        },
        ['requirements', 'decisions', 'sessions', 'morning'],
        fail.review(items),
      ),
    // 资源库的审核（R-351 / R-700）：version / from 是审核时看到的最新版本和状态，变了 Hub 返回 409；支持标为待审、指定送达会话、仅记意见与顺手建需求草稿
    reviewAsset: (
      code: string,
      body: {
        verdict: 'approved' | 'rework' | 'pending'
        comment?: string
        files?: string[]
        version?: number
        from?: 'wip' | 'pending' | 'approved' | 'rework'
        frame?: { anim: string; t: number; v: number }
        target_session?: string
        no_notify?: boolean
        create_requirement?: boolean
      },
    ) =>
      send(
        () => unwrap(api.POST('/api/assets/{ref}/review', { params: { path: { ref: code } }, body })),
        body.create_requirement ? ['assets', 'decisions', 'sessions', 'requirements'] : ['assets', 'decisions', 'sessions'],
        fail.reviewAsset(body.verdict === 'approved' ? t.verdict.pass('asset') : body.verdict === 'rework' ? t.verdict.back('asset') : t.asset.review.markPending, code),
      ),
    // 批量审核（R-393 / R-700）：dry_run 只预检个数和跳过的，不写入；意见按收件会话合并成一条送达；支持标为待审、指定送达会话、仅记意见与顺手建需求草稿
    reviewAssetBatch: (body: {
      assets: string[]
      verdict: 'approved' | 'rework' | 'pending'
      comment?: string
      dry_run?: boolean
      target_session?: string
      no_notify?: boolean
      create_requirement?: boolean
    }) =>
      send(
        () => unwrap(api.POST('/api/asset-batches', { body })),
        body.dry_run ? [] : body.create_requirement ? ['assets', 'decisions', 'sessions', 'requirements'] : ['assets', 'decisions', 'sessions'],
        fail.reviewAssetBatch(body.verdict === 'approved' ? t.verdict.pass('asset') : body.verdict === 'rework' ? t.verdict.back('asset') : t.asset.multi.markPending, body.assets.length),
      ),
    undoAssetBatch: (batchId: string) =>
      run(() => unwrap(api.POST('/api/asset-batches/undo', { body: { batch_id: batchId } })), ['assets', 'decisions', 'sessions'], fail.undoAssetBatch),
    setAssetReviewer: (key: string, allow: boolean) =>
      run(() => unwrap(api.PUT('/api/asset-reviewers/{key}', { params: { path: { key } }, body: { allow } })), ['sessions'], allow ? fail.allowAssetReviewer : fail.denyAssetReviewer),
    note: (ref: string, comment: string, files: string[]) =>
      send(() => unwrap(api.POST('/api/requirements/{ref}/notes', { params: { path: { ref } }, body: { comment, files } })), ['requirements', 'decisions', 'sessions'], fail.note(ref)),
    // move：会话在别的项目时先把需求移过去再指派（R-539，确认过才传）
    assign: (ref: string, sessionKey: string, comment = '', move = false) =>
      run(() => unwrap(api.POST('/api/requirements/{ref}/assign', { params: { path: { ref } }, body: { session_key: sessionKey, comment, ...(move ? { move_project: true } : {}) } })), ['requirements', 'decisions', 'sessions'], fail.assign(ref)),
    askReview: (ref: string, sessionKey: string, comment = '') =>
      run(() => unwrap(api.POST('/api/requirements/{ref}/reviewer', { params: { path: { ref } }, body: { session_key: sessionKey, comment } })), ['requirements', 'decisions'], fail.askReview(ref)),
    // 在会话面板上给会话发一句话（R-117、R-239、R-905）：携带 client_request_id 与可选引用，返回服务端回执
    replySession: (
      key: string,
      comment: string,
      files: string[],
      opts?: { clientRequestId?: string; quote?: { id: string; preview: string; role?: '' | 'user' | 'assistant' } },
    ) =>
      send(
        async () => {
          const r = await unwrap(
            api.POST('/api/sessions/{key}/reply', {
              params: { path: { key } },
              body: {
                comment,
                files,
                ...(opts?.clientRequestId ? { client_request_id: opts.clientRequestId } : {}),
                ...(opts?.quote ? { quote: opts.quote } : {}),
              },
            }),
          )
          void dismissNotifications([`session:${key}:waiting_approval`, `session:${key}:waiting_reply`])
          return r
        },
        ['sessions', 'decisions', 'session-turns'],
        fail.reply,
      ),
    // replySessionRaw：供统一会话工作区精确区分超时未知（先查 reply-status）与明确业务拒绝，不自动吞错
    replySessionRaw: async (
      key: string,
      comment: string,
      files: string[],
      opts?: { clientRequestId?: string; quote?: { id: string; preview: string; role?: '' | 'user' | 'assistant' } },
    ) => {
      if (uploadsBusy()) {
        toast(t.attach.wait)
        return undefined
      }
      const r = await unwrap(
        api.POST('/api/sessions/{key}/reply', {
          params: { path: { key } },
          body: {
            comment,
            files,
            ...(opts?.clientRequestId ? { client_request_id: opts.clientRequestId } : {}),
            ...(opts?.quote ? { quote: opts.quote } : {}),
          },
        }),
      )
      void dismissNotifications([`session:${key}:waiting_approval`, `session:${key}:waiting_reply`])
      refresh('sessions', 'decisions', 'session-turns')
      return r
    },
    queryReplyStatus: (key: string, clientRequestId: string) =>
      run(
        () =>
          unwrap(
            api.GET('/api/sessions/{key}/reply-status', {
              params: { path: { key }, query: { client_request_id: clientRequestId } },
            }),
          ),
        ['sessions', 'session-turns'],
        fail.queryReplyStatus,
      ),
    pinSession: (key: string, pinned: boolean) =>
      run(
        () => unwrap(api.POST('/api/sessions/{key}/pin', { params: { path: { key } }, body: { pinned } })),
        ['sessions'],
        fail.pinSession,
      ),
    renameSession: (key: string, body: { name?: string; note?: string; reset?: boolean }) =>
      run(
        () => unwrap(api.POST('/api/sessions/{key}/name', { params: { path: { key } }, body })),
        ['sessions'],
        fail.renameSession,
      ),
    markSessionRead: async (key: string, cursorAt?: string) => {
      try {
        const r = await unwrap(
          api.POST('/api/sessions/{key}/read', {
            params: { path: { key } },
            body: cursorAt ? { cursor_at: cursorAt } : {},
          }),
        )
        refresh('sessions')
        return r
      } catch {
        return undefined
      }
    },
    editQueuedMessage: (
      key: string,
      id: string,
      body: { comment?: string; files?: string[]; expected_version: number; client_request_id?: string },
    ) =>
      send(
        () =>
          unwrap(
            api.PATCH('/api/sessions/{key}/messages/{id}', {
              params: { path: { key, id } },
              body,
            }),
          ),
        ['sessions', 'decisions', 'session-turns'],
        fail.editMessage,
      ),
    withdrawQueuedMessage: (
      key: string,
      id: string,
      body: { expected_version: number; client_request_id?: string },
    ) =>
      run(
        () =>
          unwrap(
            api.POST('/api/sessions/{key}/messages/{id}/withdraw', {
              params: { path: { key, id } },
              body,
            }),
          ),
        ['sessions', 'decisions', 'session-turns'],
        fail.withdrawMessage,
      ),
    cancelSessionTurn: (key: string) =>
      run(() => unwrap(api.POST('/api/sessions/{key}/cancel', { params: { path: { key } } })), ['sessions', 'decisions', 'session-turns'], fail.cancelTurn),
    cancelSessionCompact: (key: string) =>
      run(() => unwrap(api.POST('/api/sessions/{key}/compact/cancel', { params: { path: { key } } })), ['sessions', 'session-turns'], fail.cancelCompact),
    markDone: (key: string, done: boolean) => run(() => unwrap(api.POST('/api/sessions/{key}/done', { params: { path: { key } }, body: { done } })), ['sessions'], fail.markDone),
    keepOnline: (key: string, body: { minutes?: number; extend?: boolean; clear?: boolean }) =>
      run(() => unwrap(api.POST('/api/sessions/{key}/keep-online', { params: { path: { key } }, body })), ['sessions'], body.clear ? fail.clearKeepOnline : fail.keepOnline),
    resendDecision: (ref: string) => run(() => unwrap(api.POST('/api/decisions/{ref}/resend', { params: { path: { ref } }, body: {} })), ['decisions'], fail.resend(ref)),

    createReq: (body: ReqFields) => send(() => unwrap(api.POST('/api/requirements', { body })), ['requirements'], fail.createReq),
    updateReq: (ref: string, body: ReqFields) => run(() => unwrap(api.PUT('/api/requirements/{ref}', { params: { path: { ref } }, body })), ['requirements', 'sessions'], fail.updateReq(ref)),
    // 删除：先从列表缓存里拿掉这一条、丢掉它的详情，再刷新别的——否则展开着的那一行会先去拉详情，闪出“记录不存在”
    deleteReq: (ref: string) =>
      run(async () => {
        const r = await unwrap(api.DELETE('/api/requirements/{ref}', { params: { path: { ref } } }))
        void dismissNotifications([ref, `noowner:${ref}`, `unstarted:${ref}`])
        qc.setQueryData(qk.requirements, (d: { requirements?: { code: string }[] | null } | undefined) => d && { ...d, requirements: (d.requirements ?? []).filter((x) => x.code !== ref) })
        qc.removeQueries({ queryKey: qk.requirement(ref) })
        return r
      }, ['sessions', 'plans'], fail.deleteReq(ref)),
    linkReq: (ref: string, sessionKey: string, unlink = false) =>
      run(() => unwrap(api.POST('/api/requirements/{ref}/links', { params: { path: { ref } }, body: { session_key: sessionKey, unlink } })), ['requirements', 'sessions'], fail.link(ref, unlink)),

    createPlan: (body: PlanBody & { start?: boolean }) => run(() => unwrap(api.POST('/api/plans', { body: { ...body, stages: body.stages ?? [] } })), planKeys, fail.createPlan),
    updatePlan: (ref: string, body: PlanBody) => run(() => unwrap(api.PUT('/api/plans/{ref}', { params: { path: { ref } }, body })), planKeys, fail.updatePlan(ref)),
    deletePlan: (ref: string) =>
      run(
        async () => {
          const r = await unwrap(api.DELETE('/api/plans/{ref}', { params: { path: { ref } } }))
          void dismissNotifications([ref])
          schedulePushSync()
          return r
        },
        planKeys,
        fail.deletePlan(ref),
      ),
    startPlan: (ref: string, comment = '', files: string[] = []) =>
      send(
        async () => {
          const r = await unwrap(api.POST('/api/plans/{ref}/start', { params: { path: { ref } }, body: { comment, files } }))
          void dismissNotifications([ref])
          return r
        },
        planKeys,
        fail.startPlan(ref),
      ),
    rejectPlan: (ref: string, comment = '', files: string[] = []) =>
      send(
        async () => {
          const r = await unwrap(api.POST('/api/plans/{ref}/reject', { params: { path: { ref } }, body: { comment, files } }))
          void dismissNotifications([ref])
          return r
        },
        planKeys,
        fail.rejectPlan(ref),
      ),
    passStage: (ref: string, seq: number, comment = '', files: string[] = []) =>
      send(
        async () => {
          const r = await unwrap(api.POST('/api/plans/{ref}/stages/{seq}/pass', { params: { path: { ref, seq } }, body: { comment, files } }))
          void dismissNotifications([`${ref}:S${seq}`])
          schedulePushSync()
          return r
        },
        planKeys,
        fail.passStage(ref, seq),
      ),
    reviseStage: (ref: string, seq: number, comment: string, files: string[] = []) =>
      send(
        async () => {
          const r = await unwrap(api.POST('/api/plans/{ref}/stages/{seq}/revise', { params: { path: { ref, seq } }, body: { comment, files } }))
          void dismissNotifications([`${ref}:S${seq}`])
          return r
        },
        planKeys,
        fail.reviseStage(ref, seq),
      ),

    createDevice: (name: string) => run(() => unwrap(api.POST('/api/devices', { body: { name } })), ['devices', 'sessions'], fail.createDevice),
    revokeDevice: (id: string) => run(() => unwrap(api.POST('/api/devices/{id}/revoke', { params: { path: { id } } })), ['devices', 'sessions'], fail.revokeDevice),

    deleteDevice: (id: string) => run(() => unwrap(api.DELETE('/api/devices/{id}', { params: { path: { id } } })), ['devices', 'sessions'], fail.deleteDevice),
    // 只改传入的字段（PATCH），返回的设备对象直接写回缓存：「设置 → 设备」和「设置 → Harness」读到同一份
    patchDeviceTool: (id: string, body: DeviceToolPatch) =>
      run(
        async () => {
          const dev = await unwrap(api.PATCH('/api/devices/{id}/tool-settings', { params: { path: { id } }, body }))
          syncDevice(dev)
          return dev
        },
        ['devices'],
        fail.patchDeviceTool,
      ),
    rexDevice: (id: string, body: { action: 'install' | 'start_server'; persist: boolean }) =>
      run(
        async () => {
          const dev = await unwrap(api.POST('/api/devices/{id}/rex', { params: { path: { id } }, body }))
          syncDevice(dev)
          return dev
        },
        ['devices'],
        body.action === 'install' ? fail.installDeviceRex : fail.startDeviceRex,
      ),
    probeDeviceTools: (id: string) =>
      run(() => unwrap(api.POST('/api/devices/{id}/probe-tools', { params: { path: { id } } })), ['devices'], fail.probeDeviceTools),

    updateProject: (id: string, body: { name: string; workspace_id?: string; doc_root: string; auto_dispatch?: boolean; hidden?: boolean; agent_release?: boolean; commit_on_accept?: boolean; model_policy?: 'economy' | 'balanced' | 'quality'; working_style?: string; dev_idle_enabled?: boolean; dev_idle_auto_stop?: boolean; dev_idle_minutes?: number; stall_minutes?: number; start_nudge_minutes?: number; idle_offline_enabled?: boolean; idle_offline_minutes?: number; disable_auto_start?: boolean; allow_direct_start?: boolean; disable_auto_compact?: boolean }) =>
      run(() => unwrap(api.PUT('/api/projects/{id}', { params: { path: { id } }, body })), ['projects', 'sessions', 'requirements'], fail.updateProject),
    saveProjectPath: (id: string, body: { device_id: string; path: string; old_path?: string; is_default?: boolean }) =>
      run(() => unwrap(api.PUT('/api/projects/{id}/paths', { params: { path: { id } }, body })), ['projects'], fail.saveProjectPath),
    deleteProjectPath: (id: string, device_id: string, path: string) =>
      run(() => unwrap(api.DELETE('/api/projects/{id}/paths', { params: { path: { id }, query: { device_id, path } } })), ['projects'], fail.deleteProjectPath),
    probeProjectDir: (id: string, device_id: string) =>
      run(() => unwrap(api.POST('/api/projects/{id}/probe-dir', { params: { path: { id } }, body: { device_id } })), [], fail.probeProjectDir),
    startSession: (body: { project_id?: string; role?: string; tool?: 'agy' | 'codex' | 'claude'; device?: string; cwd?: string; worktree?: boolean; model?: string; mode?: '' | 'auto' | 'accept_edits' | 'plan' | 'default'; task?: string; handoff_code?: string; wait?: boolean; timeout_sec?: number }) =>
      run(() => unwrap(api.POST('/api/sessions/start', { body })), ['sessions', 'devices', 'decisions'], fail.startSession),
    mergeProject: (id: string, into: string) =>
      run(() => unwrap(api.POST('/api/projects/{id}/merge', { params: { path: { id } }, body: { into } })), ['projects', 'sessions', 'requirements', 'decisions', 'plans'], fail.mergeProject),
    createWorkspace: (name: string, notify: NotifyConfig) => run(() => unwrap(api.POST('/api/workspaces', { body: { name, notify } })), ['projects'], fail.saveWorkspace),
    updateWorkspace: (id: string, name: string, notify: NotifyConfig) =>
      run(() => unwrap(api.PUT('/api/workspaces/{id}', { params: { path: { id } }, body: { name, notify } })), ['projects'], fail.saveWorkspace),
    deleteWorkspace: (id: string) => run(() => unwrap(api.DELETE('/api/workspaces/{id}', { params: { path: { id } } })), ['projects'], fail.deleteWorkspace),
    dismissNeedDevs: (id: string) =>
      run(
        async () => {
          const r = await unwrap(api.DELETE('/api/projects/{id}/need', { params: { path: { id } } }))
          void dismissNotifications([`need:${id}`])
          return r
        },
        ['projects'],
        fail.dismissNeed,
      ),

    logout: async () => {
      await api.POST('/api/auth/logout')
      qc.setQueryData(qk.auth, (cur: { initialized: boolean; version: string } | undefined) => ({ initialized: true, version: cur?.version ?? '', logged_in: false }))
    },
  }
}

// useBusy：给异步按钮提供 loading 状态。
export function useBusy() {
  const [busy, setBusy] = useState(false)
  const wrap = useCallback(async <T,>(fn: () => Promise<T>) => {
    setBusy(true)
    try {
      return await fn()
    } finally {
      setBusy(false)
    }
  }, [])
  return [busy, wrap] as const
}
