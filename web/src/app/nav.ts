import { createContext, useCallback, useContext, useEffect } from 'react'
import { useLocation, useNavigate, useSearchParams } from 'react-router'
import { closeMode, HistoryLog, PANEL_KEYS } from '../lib/detailNav'
import { useDesktop } from '../lib/util'

// 详情面板通过 URL 参数打开（?s=会话键、?r=需求编号、?plan=计划编号、?a=审批条目、?d=决策编号），任何页面都能打开、链接可分享。
// 桌面是右侧抽屉；手机上是一层全屏页面（R-510），关掉时按 lib/detailNav.ts 的 closeMode 退回打开前的那条记录。

const historyLog = new HistoryLog()
const histIdx = (): number | null => (window.history.state as { idx?: number } | null)?.idx ?? null

// useHistoryLog：外壳里装一次，记下每条历史记录的网址
export function useHistoryLog() {
  const { pathname, search } = useLocation()
  useEffect(() => historyLog.record(histIdx(), { pathname, search }), [pathname, search])
}

export function useOpenSession() {
  const [, setParams] = useSearchParams()
  return useCallback(
    (key: string) =>
      setParams((p) => {
        const n = new URLSearchParams(p)
        n.delete('r')
        n.delete('a')
        n.delete('d')
        n.delete('plan')
        n.delete('bk')
        n.set('s', key)
        return n
      }),
    [setParams],
  )
}

// 并排打开：某个抽屉把“点需求”接过去，在它左侧再展开一张纸（R-196 的引用预览），自己保持不动。
export const SideReqContext = createContext<((ref: string) => void) | null>(null)
// PeekContext（R-196）：抽屉里点任何引用（需求 / 决策 / 计划）都在左边那张纸里打开；没有时照旧整个切过去。
export const PeekContext = createContext<((code: string) => void) | null>(null)

// back：「在这里打开」时记下原来那个抽屉（bk 参数，如 r:R-187、a:r:R-187、plan:P-3、d:D-12、s:会话键），新抽屉顶上出现「‹ 返回」。
const withBack = (n: URLSearchParams, back?: string) => {
  if (back) n.set('bk', back)
  else n.delete('bk')
  return n
}

// useNavReq：直接把需求抽屉切到这一条（不经过左边那张纸）。
export function useNavReq() {
  const [, setParams] = useSearchParams()
  return useCallback(
    (ref: string, back?: string) =>
      setParams((p) => {
        const n = new URLSearchParams(p)
        n.delete('s')
        n.delete('a')
        n.delete('d')
        n.delete('plan')
        n.delete('q')
        n.delete('qp')
        n.set('r', ref)
        return withBack(n, back)
      }),
    [setParams],
  )
}

export function useOpenReq() {
  const side = useContext(SideReqContext)
  const open = useNavReq()
  return side ?? open
}

// 逐条确认草稿（R-133）：打开需求抽屉并按草稿队列连续处理（确认 / 搁置 / 下一条）；project 为空 = 全部项目。
export function useOpenDraftQueue() {
  const [, setParams] = useSearchParams()
  return useCallback(
    (ref: string, project: string) =>
      setParams((p) => {
        const n = new URLSearchParams(p)
        n.delete('s')
        n.delete('a')
        n.delete('d')
        n.delete('plan')
        n.set('r', ref)
        n.delete('bk')
        n.set('q', 'drafts')
        if (project) n.set('qp', project)
        else n.delete('qp')
        return n
      }),
    [setParams],
  )
}

export function useOpenPlan() {
  const [, setParams] = useSearchParams()
  return useCallback(
    (ref: string, back?: string) =>
      setParams((p) => {
        const n = new URLSearchParams(p)
        n.delete('s')
        n.delete('r')
        n.delete('a')
        n.delete('d')
        n.set('plan', ref)
        return withBack(n, back)
      }),
    [setParams],
  )
}

// useOpenDecision：打开历史决策详情抽屉（?d=D-x，R-432），关掉其它抽屉。
export function useOpenDecision() {
  const [, setParams] = useSearchParams()
  return useCallback(
    (ref: string, back?: string) =>
      setParams((p) => {
        const n = new URLSearchParams(p)
        for (const k of ['s', 'r', 'plan', 'a', 'q', 'qp']) n.delete(k)
        n.set('d', ref)
        return withBack(n, back)
      }),
    [setParams],
  )
}

// useParamPage：页面自己用网址参数开的手机全屏页 / 面板（通讯的对话页 ?chat=、新建需求 ?new=、编辑计划 ?pe= 等，R-510），
// 关掉的办法和详情页同一套（lib/detailNav.ts closeMode）：手机上退回打开前那条记录，浏览器返回键也能关；直接进来时原地去掉参数。
// 返回 [当前值, 打开, 关闭, 换成别的详情]。
export function useParamPage(key: string) {
  const [params, setParams] = useSearchParams()
  const { pathname, search } = useLocation()
  const navigate = useNavigate()
  const desktop = useDesktop()
  const open = useCallback(
    (v = '1') =>
      setParams((p) => {
        const n = new URLSearchParams(p)
        n.set(key, v)
        return n
      }),
    [setParams, key],
  )
  const close = useCallback(() => {
    if (!new URLSearchParams(search).has(key)) return
    const mode = closeMode({ pathname, search }, historyLog.prev(histIdx()), !desktop)
    if (mode === 'pop') return void navigate(-1)
    setParams(
      (p) => {
        const n = new URLSearchParams(p)
        n.delete(key)
        return n
      },
      { replace: mode === 'replace' },
    )
  }, [setParams, pathname, search, navigate, desktop, key])
  // swap：关掉这一层、原地换成别的详情（新建需求建好后直接打开它）：替换当前记录，不新加，返回键回到打开前
  const swap = useCallback(
    (set: Record<string, string>) =>
      setParams(
        (p) => {
          const n = new URLSearchParams(p)
          n.delete(key)
          for (const k of PANEL_KEYS) n.delete(k)
          for (const [k, v] of Object.entries(set)) n.set(k, v)
          return n
        },
        { replace: true },
      ),
    [setParams, key],
  )
  return [params.get(key), open, close, swap] as const
}

export function usePanelParams() {
  const [params, setParams] = useSearchParams()
  const { pathname, search } = useLocation()
  const navigate = useNavigate()
  const desktop = useDesktop()
  const close = useCallback(() => {
    const mode = closeMode({ pathname, search }, historyLog.prev(histIdx()), !desktop)
    if (mode === 'pop') return void navigate(-1)
    setParams(
      (p) => {
        const n = new URLSearchParams(p)
        for (const k of PANEL_KEYS) n.delete(k)
        return n
      },
      { replace: mode === 'replace' },
    )
  }, [setParams, pathname, search, navigate, desktop])
  // a：审批抽屉（R-177），值是「要你处理」条目的键（见 app/asks.tsx）；d：历史决策详情抽屉（R-432）
  return { session: params.get('s'), req: params.get('r'), plan: params.get('plan'), ask: params.get('a'), dec: params.get('d'), close }
}

// useOpenAsk：打开审批抽屉（?a=键，R-177；键见 app/asks.tsx），关掉其它抽屉。
export function useOpenAsk() {
  const [, setParams] = useSearchParams()
  return useCallback(
    (key: string, back?: string) =>
      setParams((p) => {
        const n = new URLSearchParams(p)
        for (const k of ['s', 'r', 'plan', 'd', 'q', 'qp']) n.delete(k)
        n.set('a', key)
        return withBack(n, back)
      }),
    [setParams],
  )
}

// useGoBack（R-196）：「在这里打开」之后回到原来那个抽屉。label 是顶上「‹ 返回 …」里写的编号（会话写「会话」）。
export function useGoBack() {
  const [params, setParams] = useSearchParams()
  const bk = params.get('bk')
  const go = useCallback(
    () =>
      setParams((p) => {
        const n = new URLSearchParams(p)
        const b = n.get('bk') ?? ''
        const i = b.indexOf(':')
        if (i < 0) return n
        const kind = b.slice(0, i)
        const v = b.slice(i + 1)
        for (const k of ['s', 'r', 'plan', 'a', 'd', 'q', 'qp', 'bk']) n.delete(k)
        n.set(kind === 'plan' ? 'plan' : kind, v)
        return n
      }),
    [setParams],
  )
  if (!bk || bk.indexOf(':') < 0) return null
  const kind = bk.slice(0, bk.indexOf(':'))
  const v = bk.slice(bk.indexOf(':') + 1)
  // 审批抽屉的键形如 r:R-187、d:D-12、p:P-3；会话没有编号
  const code = kind === 'a' ? (/^[rdpgxo]:/.test(v) ? v.slice(2) : '') : kind === 's' ? '' : v
  return { kind, code, go }
}
