import { useState } from 'react'
import { t } from '../i18n'
import { useDesktop, useMedia } from '../lib/util'
import { PageHeader } from '../ui/base'
import { useFillHeight } from '../app/pool'
import { LinkBody } from '../app/link'

// 连接页（R-507）：外部服务发来的事件，按规则存档或唤醒会话。原是通讯页的页签，用户验收时要求单独成一级菜单（D-8910）。
// 桌面两栏（左接收地址、右事件 / 规则 / 事件类型），双栏时整页填满、两栏各自滚动；手机单栏，点进地址是全屏页。
export default function LinkPage() {
  const desktop = useDesktop()
  const twoCol = useMedia('(min-width: 1024px)')
  const [bodyEl, setBodyEl] = useState<HTMLDivElement | null>(null)
  const fillH = useFillHeight(bodyEl, twoCol)
  if (!desktop)
    return (
      <div className="min-w-0">
        <h1 className="mb-4 font-display text-h-page text-fg">{t.link.title}</h1>
        <LinkBody desktop={false} />
      </div>
    )
  return (
    <div className="min-w-0">
      <PageHeader title={t.link.title} subtitle={t.link.subtitle} />
      <LinkBody desktop fillH={fillH} setBodyEl={setBodyEl} />
    </div>
  )
}
