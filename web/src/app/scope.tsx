import { createContext, useCallback, useContext, useEffect, useMemo, type ReactNode } from 'react'
import { Navigate, useLocation } from 'react-router'
import type { Project } from '../api/client'
import { useProjects } from '../api/queries'
import { useSpaces, type Space } from '../api/workspaces'
import { t } from '../i18n'
import { ALL, entryScope, inScope as scopeHas, legacyTarget, parseScope, parseScopeKey, scopedPath, scopeKey, sectionOf, writeDefault, type Scope, type Section } from '../lib/scope'
import { isStandaloneDisplay, readColdStartRoute } from '../mobile/navigation/state'
import { loadPref, savePref } from '../lib/util'

// 当前范围（R-510）：从网址前缀解析，作为全局 context。每个标签页各自一个范围：
// - sessionStorage 记本标签页的范围（停在凭据、设置这类全局页面时，侧栏仍按它显示）；
// - localStorage 记「最后关闭的标签页的范围」（pagehide 时写），新开的标签页打开「/」时按它进入。
// 所有存储读写都可能抛错（隐私模式、禁用站点数据），一律包 try/catch，失败时退回「全部」。

const TAB_KEY = 'ks.scope.tab'
const CLOSED_KEY = 'ks.scope.lastClosed'

function readTab(): string | null {
  try {
    return sessionStorage.getItem(TAB_KEY)
  } catch {
    return null
  }
}
function writeTab(k: string) {
  try {
    sessionStorage.setItem(TAB_KEY, k)
  } catch {
    /* 存不了就只在内存里 */
  }
}
function readClosed(): string | null {
  try {
    return localStorage.getItem(CLOSED_KEY)
  } catch {
    return null
  }
}
function writeClosed(k: string) {
  try {
    localStorage.setItem(CLOSED_KEY, k)
  } catch {
    /* 忽略 */
  }
}

// 打开「/」或旧链接时落到的范围
export const entry = (): Scope => entryScope(readTab(), readClosed())

export type ScopeValue = {
  scope: Scope
  section: Section | null // 当前在范围内哪一页；在全局页面时为 null
  // to：当前范围下的页面地址，如 to('requirements')、to('shares/new', 'with=R-1')
  to: (page?: string, search?: string) => string
  inScope: (projectId: string | null | undefined) => boolean
  project?: Project // 单项目范围的项目
  space?: Space // 工作空间范围的工作空间
  members?: string[] // 工作空间的项目；还没取到时为 undefined
  projectId?: string // 只在单项目范围有值：现有按项目过滤的接口直接用它
  // query：多项目范围查询的参数（R-510，后端 project_id / space_id 二选一）；全部范围为空对象
  query: { project_id?: string; space_id?: string }
  name: string // 范围名：全部 / 项目名 / 工作空间名
  missing: boolean // 网址里的项目 / 工作空间不存在
}

const Ctx = createContext<ScopeValue | null>(null)

export function ScopeProvider({ children }: { children: ReactNode }) {
  const { pathname } = useLocation()
  const parsed = useMemo(() => parseScope(pathname), [pathname])
  const scope = useMemo<Scope>(() => parsed?.scope ?? parseScopeKey(readTab()) ?? ALL, [parsed])
  const key = scopeKey(scope)
  const projects = useProjects()
  const spaces = useSpaces()

  // 本标签页的范围：停在范围内页面时记下
  useEffect(() => {
    if (parsed) writeTab(key)
  }, [parsed, key])
  // 关闭标签页（以及刷新、离开）时记为「最后关闭的标签页的范围」
  useEffect(() => {
    const onHide = () => writeClosed(key)
    window.addEventListener('pagehide', onHide)
    return () => window.removeEventListener('pagehide', onHide)
  }, [key])

  const value = useMemo<ScopeValue>(() => {
    const list = projects.data?.projects ?? []
    const project = scope.kind === 'project' ? list.find((p) => p.id === scope.id) : undefined
    const space = scope.kind === 'workspace' ? (spaces.data ?? []).find((w) => w.id === scope.id) : undefined
    const members = scope.kind === 'workspace' ? space?.project_ids : undefined
    const missing = scope.kind === 'project' ? !!projects.data && !project : scope.kind === 'workspace' ? !!spaces.data && !space : false
    return {
      scope,
      section: parsed ? sectionOf(parsed.rest) : null,
      to: (page = '', search = '') => scopedPath(scope, page, search),
      inScope: (pid) => scopeHas(scope, pid, members),
      project,
      space,
      members,
      projectId: scope.kind === 'project' ? scope.id : undefined,
      query: scope.kind === 'project' ? { project_id: scope.id } : scope.kind === 'workspace' ? { space_id: scope.id } : {},
      name: scope.kind === 'all' ? t.scope.all : (project?.name ?? space?.name ?? ''),
      missing,
    }
  }, [scope, parsed, projects.data, spaces.data])

  return <Ctx.Provider value={value}>{children}</Ctx.Provider>
}

const fallbackValue: ScopeValue = {
  scope: ALL,
  section: null,
  to: (page = '', search = '') => scopedPath(ALL, page, search),
  inScope: () => true,
  query: {},
  name: '',
  missing: false,
}

// useScope：范围 context。Shell 之外（访客页、登录页）没有 Provider，按「全部」处理。
export function useScope(): ScopeValue {
  return useContext(Ctx) ?? fallbackValue
}

// useScopedTo：只要拼地址时用
export function useScopedTo() {
  const { scope } = useScope()
  return useCallback((page = '', search = '') => scopedPath(scope, page, search), [scope])
}

// ScopeEntry：「/」和旧网址的落点。
// 优先级：显式旧链接 / 深链接 > 主屏独立模式冷启动安全恢复 > 默认范围工作台。
export function ScopeEntry() {
  const { pathname, search } = useLocation()
  const fb = entry()
  const legacy = legacyTarget(pathname, search, fb)
  if (legacy) return <Navigate to={legacy} replace />
  const cold = readColdStartRoute({ standalone: isStandaloneDisplay(), pathname, search })
  return <Navigate to={cold ?? scopedPath(fb)} replace />
}

// 写操作（新建需求、建分享）落到哪个项目（R-510）：上次用的项目各处共用一个键。
const LAST_PROJECT = 'ks.newreq.project'
export const rememberProject = (id: string | undefined) => savePref(LAST_PROJECT, id ?? '')

// useWriteTarget：候选项目与默认落点。multi = 全部 / 工作空间范围，这时必须明确选项目：
// 候选只限范围内的项目（工作空间只含其中的项目，隐藏的不列）；默认上次用的，不在候选里就不预选。
export function useWriteTarget() {
  const sc = useScope()
  const projects = useProjects()
  return useMemo(() => {
    const candidates = (projects.data?.projects ?? []).filter((p) => !p.hidden && sc.inScope(p.id))
    const last = loadPref<string>(LAST_PROJECT, '')
    return {
      multi: sc.scope.kind !== 'project',
      scopeKind: sc.scope.kind,
      candidates,
      last,
      // 每次打开表单时取：上次用的可能刚变
      defaultId: () => writeDefault(sc.scope, candidates.map((p) => p.id), loadPref<string>(LAST_PROJECT, '')),
    }
  }, [projects.data, sc])
}
