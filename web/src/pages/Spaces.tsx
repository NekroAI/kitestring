import { useEffect, useState } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { FolderGit2, Layers, Pencil, Plus, Trash2 } from 'lucide-react'
import { useProjects } from '../api/queries'
import { useSpaceActions, useSpaces, type Space } from '../api/workspaces'
import { t } from '../i18n'
import { scopedPath, searchProjects } from '../lib/scope'
import { SettingsFrame, type SettingsCat } from '../ui/settingsFrame'
import { Badge, Button, Card, CardSkeleton, Checkbox, Empty, Field, Input, PageHeader, Tip } from '../ui/base'
import { Modal, useConfirm } from '../ui/overlay'
import { useScope } from '../app/scope'

// 工作空间（R-510）：管理页（全局，/workspaces）和工作空间范围里的「工作空间设置」。
// 数据与写操作在 api/workspaces.ts。

// SpaceEditor：新建 / 改名 / 调整项目共用一个弹窗。
function SpaceEditor({ open, space, onClose, onSaved }: { open: boolean; space?: Space; onClose: () => void; onSaved?: (s: Space) => void }) {
  const projects = useProjects()
  const act = useSpaceActions()
  const [name, setName] = useState('')
  const [ids, setIds] = useState<string[]>([])
  const [q, setQ] = useState('')
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    if (!open) return
    setName(space?.name ?? '')
    setIds(space?.project_ids ?? [])
    setQ('')
  }, [open, space])
  const list = searchProjects(projects.data?.projects ?? [], q)
  const save = async () => {
    setBusy(true)
    let out: Space | undefined
    if (!space) out = await act.create(name.trim(), ids)
    else {
      const changed = ids.join() !== space.project_ids.join()
      const ok = name.trim() !== space.name || changed ? await act.update(space, { name: name.trim(), project_ids: changed ? ids : undefined }) : true
      if (ok) out = { ...space, name: name.trim(), project_ids: ids }
    }
    setBusy(false)
    if (out) {
      onSaved?.(out)
      onClose()
    }
  }
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={space ? space.name : t.spaces.create}
      description={t.spaces.hint}
      footer={
        <>
          <Button onClick={onClose}>{t.common.cancel}</Button>
          <Button variant="primary" loading={busy} disabled={!name.trim()} onClick={() => void save()}>
            {space ? t.common.save : t.common.create}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <Field label={t.spaces.name}>
          <Input value={name} placeholder={t.spaces.namePlaceholder} onChange={(e) => setName(e.target.value)} />
        </Field>
        <div>
          <div className="mb-1.5 flex items-baseline justify-between">
            <span className="text-[13px] font-medium text-fg-2">{t.spaces.projects}</span>
            <span className="text-xs text-fg-3 tabular">{t.spaces.projectCount(ids.length)}</span>
          </div>
          <Input value={q} placeholder={t.scope.search} onChange={(e) => setQ(e.target.value)} />
          <div className="mt-2 max-h-64 overflow-y-auto">
            {list.length ? (
              list.map((p) => (
                <Checkbox key={p.id} checked={ids.includes(p.id)} onChange={(on) => setIds(on ? [...ids, p.id] : ids.filter((x) => x !== p.id))} hint={p.remote || undefined}>
                  <span className="inline-flex items-center gap-1.5">
                    {p.name}
                    {p.hidden && <Badge tone="neutral">{t.scope.hidden}</Badge>}
                  </span>
                </Checkbox>
              ))
            ) : (
              <p className="px-1 py-3 text-sm text-fg-3">{t.scope.noMatch}</p>
            )}
          </div>
        </div>
      </div>
    </Modal>
  )
}

function SpaceRow({ s, onEdit }: { s: Space; onEdit: () => void }) {
  const projects = useProjects()
  const act = useSpaceActions()
  const confirm = useConfirm()
  const names = s.project_ids.map((id) => (projects.data?.projects ?? []).find((p) => p.id === id)?.name).filter(Boolean)
  return (
    <div className="flex items-center gap-3 px-4 py-3">
      <Layers className="size-4 shrink-0 text-fg-3" />
      <Link to={scopedPath({ kind: 'workspace', id: s.id })} className="min-w-0 flex-1">
        <span className="block truncate text-sm font-medium text-fg hover:text-accent">{s.name}</span>
        <span className="block truncate text-xs text-fg-3">{names.length ? names.join('、') : t.spaces.noProjects}</span>
      </Link>
      <Tip content={t.common.edit}>
        <Button size="icon-sm" variant="ghost" aria-label={t.common.edit} onClick={onEdit}>
          <Pencil className="size-3.5" />
        </Button>
      </Tip>
      <Tip content={t.common.delete}>
        <Button
          size="icon-sm"
          variant="ghost"
          aria-label={t.common.delete}
          onClick={async () => (await confirm({ title: t.spaces.removeConfirm(s.name), description: t.spaces.removeBody, danger: true, confirmText: t.common.delete })) && void act.remove(s.id)}
        >
          <Trash2 className="size-3.5" />
        </Button>
      </Tip>
    </div>
  )
}

// 工作空间管理（全局页面）
export default function SpacesPage() {
  const spaces = useSpaces()
  const [editing, setEditing] = useState<Space | 'new' | null>(null)
  // 空间切换里的「新建工作空间」带 ?new=1 进来（R-520）：直接打开新建框，并去掉参数
  const [params, setParams] = useSearchParams()
  useEffect(() => {
    if (params.get('new') !== '1') return
    setEditing('new')
    setParams((p) => (p.delete('new'), p), { replace: true })
  }, [params, setParams])
  const navigate = useNavigate()
  const list = spaces.data ?? []
  return (
    <div className="max-w-3xl">
      <PageHeader
        title={t.spaces.title}
        subtitle={t.spaces.hint}
        actions={
          <Button variant="primary" icon={<Plus className="size-4" />} onClick={() => setEditing('new')}>
            {t.spaces.create}
          </Button>
        }
      />
      {spaces.isPending ? (
        <CardSkeleton rows={2} />
      ) : list.length ? (
        <Card className="divide-y divide-line overflow-hidden">
          {list.map((s) => (
            <SpaceRow key={s.id} s={s} onEdit={() => setEditing(s)} />
          ))}
        </Card>
      ) : (
        <Card>
          <Empty icon={<Layers />} title={t.spaces.empty}>
            {t.spaces.emptySub}
          </Empty>
        </Card>
      )}
      <SpaceEditor
        open={editing !== null}
        space={editing && editing !== 'new' ? editing : undefined}
        onClose={() => setEditing(null)}
        onSaved={(s) => editing === 'new' && navigate(scopedPath({ kind: 'workspace', id: s.id }))}
      />
    </div>
  )
}

// 工作空间设置（工作空间范围里的设置页）：改名、调整项目、删除。
export function SpaceSettingsPage() {
  const { space, scope, missing } = useScope()
  const spaces = useSpaces()
  const act = useSpaceActions()
  const confirm = useConfirm()
  const navigate = useNavigate()
  const projects = useProjects()
  const [editing, setEditing] = useState(false)
  if (spaces.isPending) return <CardSkeleton rows={2} />
  if (!space || missing)
    return (
      <Card>
        <Empty icon={<Layers />} title={t.scope.notFoundSpace} action={<Link to={scopedPath({ kind: 'all' })} className="text-sm text-accent">{t.scope.backAll}</Link>}>
          {scope.kind === 'workspace' ? t.scope.notFoundSpaceSub : undefined}
        </Empty>
      </Card>
    )
  const names = space.project_ids.map((id) => (projects.data?.projects ?? []).find((p) => p.id === id)).filter((p) => !!p)
  const cats: SettingsCat[] = [
    { id: 'projects', label: t.projects.cats.spaceProjects, icon: FolderGit2, body: (
      <div className="space-y-3">
        <Button icon={<Pencil className="size-4" />} onClick={() => setEditing(true)}>{t.spaces.editProjects}</Button>
        <Card className="divide-y divide-line">
          {names.length ? (
            names.map((p) => (
              <Link key={p.id} to={scopedPath({ kind: 'project', id: p.id })} className="block px-4 py-2.5 hover:bg-hover/60">
                <span className="block truncate text-sm text-fg">{p.name}</span>
                {p.remote && <span className="block truncate font-mono text-xs text-fg-3">{p.remote}</span>}
              </Link>
            ))
          ) : (
            <p className="px-4 py-3 text-sm text-fg-3">{t.spaces.noProjects}</p>
          )}
        </Card>
      </div>
    ) },
    { id: 'remove', label: t.projects.cats.spaceRemove, icon: Trash2, tone: 'danger', foot: true, body: (
      <div className="max-w-xl space-y-3">
        <p className="text-sm leading-relaxed text-fg-2">{t.spaces.removeBody}</p>
        <Button
          variant="danger"
          icon={<Trash2 className="size-4" />}
          onClick={async () => {
            if (!(await confirm({ title: t.spaces.removeConfirm(space.name), description: t.spaces.removeBody, danger: true, confirmText: t.common.delete }))) return
            if (await act.remove(space.id)) navigate(scopedPath({ kind: 'all' }))
          }}
        >
          {t.spaces.remove}
        </Button>
      </div>
    ) },
  ]
  return (
    <>
      <SettingsFrame title={t.spaces.settingsTitle} subtitle={space.name} cats={cats} />
      <SpaceEditor open={editing} space={space} onClose={() => setEditing(false)} />
    </>
  )
}
