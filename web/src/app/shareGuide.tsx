// 访问地址配置教程抽屉（R-635）：
// 1. PublicGuide：「设置 → 访问地址 → 对外地址」下方点开，说明公网访问的好处，并按部署方式（已有反向代理 / Cloudflare Tunnel / 公网直连）给出步骤与命令。
// 2. ShareGuide：「设置 → 访问地址 → 分享地址」下方点开，给出两条 Cloudflare 接法（公网直连 + Origin Rule / Cloudflare Tunnel）。
// 两处均按 Hub 返回的 hub_platform 自动识别并默认选中运行 Hub 的设备系统，并展示真实的本机 Hub 监听地址与端口。
import { useState, type ReactNode } from 'react'
import { Check, Copy, ExternalLink, Sparkles, TriangleAlert } from 'lucide-react'
import { toast } from 'sonner'
import { t } from '../i18n'
import { copyText, cx } from '../lib/util'
import type { Platform } from '../lib/deviceGuide'
import {
  CLOUDFLARE_DOCS_VERIFIED,
  CLOUDFLARE_IPS_URL,
  CLOUDFLARE_ORIGIN_RULES_DOCS,
  CLOUDFLARE_TUNNEL_DOCS,
  PUBLIC_TUNNEL_NAME,
  caddyConfigSnippet,
  hubPlatformToOS,
  installCloudflaredCmd,
  nginxConfigSnippet,
  parseHubListenAddr,
  resolvePublicHost,
  resolveShareHost,
  tunnelConfigPath,
  tunnelConfigYml,
  tunnelLoginCreateCmd,
  tunnelRouteCmd,
  tunnelRunCmd,
  tunnelServiceCmd,
  type ProxyTool,
  type PublicGuideMode,
  type ShareGuideMode,
} from '../lib/shareGuide'
import { Button, Segmented, Tip } from '../ui/base'
import { Panel } from '../ui/overlay'
import { CommandBlock } from './deviceGuide'

function Step({ n, title, children }: { n: number; title: ReactNode; children: ReactNode }) {
  return (
    <li className="flex gap-3">
      <span className="mt-px flex size-5 shrink-0 items-center justify-center rounded-full bg-accent-soft text-[11px] font-semibold text-accent">{n}</span>
      <div className="min-w-0 flex-1 space-y-2">
        <div className="text-sm font-medium text-fg">{title}</div>
        {children}
      </div>
    </li>
  )
}

function Note({ children, warn }: { children: ReactNode; warn?: boolean }) {
  return (
    <p className={cx('text-[13px] leading-relaxed', warn ? 'flex gap-1.5 text-wait' : 'text-fg-3')}>
      {warn && <TriangleAlert className="mt-[3px] size-3.5 shrink-0" />}
      <span>{children}</span>
    </p>
  )
}

function CopyValueBox({ label, value, hint, warn }: { label: string; value: string; hint: string; warn?: boolean }) {
  return (
    <div className="rounded-xl border border-line bg-sunken/70 px-3.5 py-2.5" data-hub-endpoint="">
      <div className="flex items-center justify-between gap-3">
        <div className="min-w-0">
          <div className="text-xs font-medium text-fg-3">{label}</div>
          <code className="mt-0.5 block font-mono text-sm font-medium text-fg [overflow-wrap:anywhere]">{value}</code>
        </div>
        <Tip content={t.common.copy}>
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={t.common.copy}
            onClick={async () => (await copyText(value)) && toast.success(t.common.copied)}
          >
            <Copy className="size-3.5" />
          </Button>
        </Tip>
      </div>
      <p className={cx('mt-1 text-xs leading-relaxed', warn ? 'flex gap-1.5 text-wait' : 'text-fg-3')}>
        {warn && <TriangleAlert className="mt-[2px] size-3.5 shrink-0" />}
        <span>{hint}</span>
      </p>
    </div>
  )
}

function HubPlatformBar({
  platform,
  detected,
  overridden,
  onChange,
}: {
  platform: Platform
  detected: boolean
  overridden: boolean
  onChange: (p: Platform) => void
}) {
  return (
    <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5" data-hub-platform-picker={platform}>
      <span className="text-[13px] text-fg-3">{t.settings.account.share.guide.tunnel.platform}</span>
      <Segmented
        size="sm"
        value={platform}
        onChange={onChange}
        options={[
          { value: 'mac', label: t.settings.devices.g.mac },
          { value: 'linux', label: t.settings.devices.g.linux },
          { value: 'windows', label: t.settings.devices.g.windows },
        ]}
      />
      {detected && !overridden && (
        <span className="text-xs text-fg-3" data-hub-platform-auto="">
          {t.settings.account.publicGuide.autoDetected}
        </span>
      )}
    </div>
  )
}

export function PublicGuide({
  open,
  listenAddr,
  hubPlatform,
  publicUrl,
  onClose,
}: {
  open: boolean
  listenAddr?: string
  hubPlatform?: string
  publicUrl?: string
  onClose: () => void
}) {
  const G = t.settings.account.publicGuide
  const SG = t.settings.account.share.guide
  const [mode, setMode] = useState<PublicGuideMode>('proxy')
  const [proxyTool, setProxyTool] = useState<ProxyTool>('caddy')
  const [pickedPlatform, setPickedPlatform] = useState<Platform | null>(null)
  const auto = hubPlatformToOS(hubPlatform, typeof navigator !== 'undefined' ? navigator.userAgent : '')
  const platform = pickedPlatform ?? auto.platform
  const hub = parseHubListenAddr(listenAddr)
  const { host, isExample } = resolvePublicHost(publicUrl)

  const modes: { id: PublicGuideMode; name: string; tag: string; desc: string }[] = [
    { id: 'proxy', name: G.proxyName, tag: G.proxyTag, desc: G.proxyDesc },
    { id: 'tunnel', name: G.tunnelName, tag: G.tunnelTag, desc: G.tunnelDesc },
    { id: 'direct', name: G.directName, tag: G.directTag, desc: G.directDesc },
  ]

  return (
    <Panel open={open} onClose={onClose} wide title={G.title} subtitle={G.subtitle}>
      <div className="space-y-5" data-public-guide={mode}>
        {/* 开头讲清配了对外地址带来的好处 */}
        <div className="rounded-xl border border-accent/25 bg-accent-soft/35 p-3.5" data-public-guide-benefits="">
          <div className="mb-1.5 flex items-center gap-1.5 text-xs font-semibold text-fg">
            <Sparkles className="size-3.5 text-accent" />
            <span>{G.whyTitle}</span>
          </div>
          <p className="text-xs leading-relaxed text-fg-2">{G.whyLead}</p>
          <ul className="mt-1.5 list-disc space-y-1 pl-4 text-xs leading-relaxed text-fg-2">
            <li>{G.whyRemote}</li>
            <li>{G.whyShare}</li>
            <li>{G.whyDevices}</li>
          </ul>
        </div>

        {/* 按部署方式分路径 */}
        <div>
          <div className="mb-2 text-xs font-medium text-fg-3">{G.pickLabel}</div>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-3" role="radiogroup" aria-label={G.pickLabel}>
            {modes.map((m) => {
              const active = mode === m.id
              return (
                <button
                  key={m.id}
                  type="button"
                  role="radio"
                  aria-checked={active}
                  data-public-mode={m.id}
                  onClick={() => setMode(m.id)}
                  className={cx(
                    'flex flex-col items-start rounded-xl border p-3 text-left transition-colors',
                    active ? 'border-accent bg-accent-soft/50' : 'border-line bg-surface hover:border-line-strong hover:bg-hover/60',
                  )}
                >
                  <div className="flex w-full items-center gap-1.5">
                    <span className={cx('text-sm font-semibold', active ? 'text-accent' : 'text-fg')}>{m.name}</span>
                    <span className="ml-auto flex size-4 shrink-0 items-center justify-center rounded-full border border-line-strong">
                      {active && <Check className="size-3 text-accent" strokeWidth={2.5} />}
                    </span>
                  </div>
                  <div className="mt-0.5 text-xs font-medium text-fg-2">{m.tag}</div>
                  <p className="mt-1 text-xs leading-relaxed text-fg-3">{m.desc}</p>
                </button>
              )
            })}
          </div>
        </div>

        {/* 本机 Hub 实际监听地址 / 端口 */}
        {mode === 'direct' ? (
          <CopyValueBox
            label={SG.hubPortLabel}
            value={hub.port}
            hint={hub.loopbackOnly ? SG.hubPortHintLoopback(hub.raw) : SG.hubPortHint(hub.raw)}
            warn={hub.loopbackOnly}
          />
        ) : (
          <CopyValueBox label={SG.hubAddrLabel} value={hub.localUrl} hint={SG.hubAddrHint(hub.raw)} />
        )}

        {isExample && <Note>{SG.exampleHostNote(host)}</Note>}

        {mode === 'proxy' ? (
          <div className="space-y-4">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-[13px] text-fg-3">{G.proxy.toolLabel}</span>
              <Segmented
                size="sm"
                value={proxyTool}
                onChange={setProxyTool}
                options={[
                  { value: 'caddy', label: G.proxy.caddy },
                  { value: 'nginx', label: G.proxy.nginx },
                ]}
              />
            </div>

            <ol className="space-y-5 text-sm text-fg-2">
              <Step n={1} title={G.proxy.step1Title}>
                <p className="text-[13px] leading-relaxed text-fg-2">{G.proxy.step1Body(host)}</p>
              </Step>

              <Step n={2} title={G.proxy.step2Title}>
                <p className="text-[13px] leading-relaxed text-fg-2">
                  {proxyTool === 'caddy' ? G.proxy.step2Caddy : G.proxy.step2Nginx}
                </p>
                <CommandBlock
                  cmd={proxyTool === 'caddy' ? caddyConfigSnippet(host, hub.localUrl) : nginxConfigSnippet(host, hub.localUrl)}
                />
                <Note>{G.proxy.step2Note}</Note>
              </Step>

              <Step n={3} title={G.finalTitle}>
                <p className="text-[13px] leading-relaxed text-fg-2">{G.finalBody(host)}</p>
                <Note>{G.finalCheck}</Note>
              </Step>
            </ol>
          </div>
        ) : mode === 'tunnel' ? (
          <div className="space-y-4">
            <HubPlatformBar
              platform={platform}
              detected={auto.detected}
              overridden={pickedPlatform !== null}
              onChange={setPickedPlatform}
            />

            <ol className="space-y-5 text-sm text-fg-2">
              <Step n={1} title={G.tunnel.step1Title}>
                <p className="text-[13px] leading-relaxed text-fg-2">{G.tunnel.step1Body}</p>
                <CommandBlock cmd={installCloudflaredCmd(platform)} />
                {platform === 'linux' && <Note>{SG.tunnel.step1LinuxNote}</Note>}
                {platform === 'windows' && <Note>{SG.tunnel.step1WinNote}</Note>}
              </Step>

              <Step n={2} title={G.tunnel.step2Title}>
                <p className="text-[13px] leading-relaxed text-fg-2">{G.tunnel.step2Body}</p>
                <CommandBlock cmd={tunnelLoginCreateCmd(PUBLIC_TUNNEL_NAME)} />
                <Note>{G.tunnel.step2Note}</Note>
              </Step>

              <Step n={3} title={G.tunnel.step3Title}>
                <p className="text-[13px] leading-relaxed text-fg-2">{G.tunnel.step3Route}</p>
                <CommandBlock cmd={tunnelRouteCmd(host, PUBLIC_TUNNEL_NAME)} />
                <p className="text-[13px] leading-relaxed text-fg-2">{G.tunnel.step3Config(tunnelConfigPath(platform))}</p>
                <CommandBlock cmd={tunnelConfigYml(platform, host, hub.localUrl)} />
                <Note>{G.tunnel.step3Note}</Note>
              </Step>

              <Step n={4} title={G.tunnel.step4Title}>
                <p className="text-[13px] leading-relaxed text-fg-2">{G.tunnel.step4Body}</p>
                <CommandBlock cmd={tunnelRunCmd(PUBLIC_TUNNEL_NAME)} />
                <p className="text-[13px] leading-relaxed text-fg-2">{G.tunnel.step4Service}</p>
                <CommandBlock cmd={tunnelServiceCmd(platform)} />
              </Step>

              <Step n={5} title={G.finalTitle}>
                <p className="text-[13px] leading-relaxed text-fg-2">{G.finalBody(host)}</p>
                <Note>{G.finalCheck}</Note>
              </Step>
            </ol>
          </div>
        ) : (
          <ol className="space-y-5 text-sm text-fg-2">
            <Step n={1} title={G.direct.step1Title}>
              <p className="text-[13px] leading-relaxed text-fg-2">{G.direct.step1Body}</p>
              <Note>{G.direct.step1Note}</Note>
            </Step>

            <Step n={2} title={G.direct.step2Title}>
              <p className="text-[13px] leading-relaxed text-fg-2">{G.direct.step2Body(host, hub.port)}</p>
              <Note>{G.direct.step2Note}</Note>
            </Step>

            <Step n={3} title={G.direct.step3Title}>
              <p className="text-[13px] leading-relaxed text-fg-2">{G.direct.step3Body}</p>
              <ul className="list-disc space-y-1.5 pl-4 text-[13px] leading-relaxed text-fg-2">
                <li>{G.direct.step3Strict}</li>
                <li>{G.direct.step3Flexible}</li>
              </ul>
            </Step>

            <Step n={4} title={G.finalTitle}>
              <p className="text-[13px] leading-relaxed text-fg-2">{G.finalBody(host)}</p>
              <Note>{G.finalCheck}</Note>
            </Step>
          </ol>
        )}

        {/* 注意事项 */}
        <div className="rounded-xl border border-line bg-sunken/70 p-3.5" data-public-guide-notices="">
          <div className="mb-2 flex items-center gap-1.5 text-xs font-semibold text-fg">
            <TriangleAlert className="size-3.5 text-wait" />
            <span>{G.noticesTitle}</span>
          </div>
          <ul className="list-disc space-y-1.5 pl-4 text-xs leading-relaxed text-fg-2">
            <li>{G.noticeHttps}</li>
            <li>{G.noticeProxy}</li>
            <li>{G.noticeSeparate}</li>
          </ul>
        </div>

        {/* 核对日期与官方文档链接 */}
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5 border-t border-line pt-3 text-xs text-fg-3">
          <span>{G.verified(CLOUDFLARE_DOCS_VERIFIED)}</span>
          <a href={CLOUDFLARE_ORIGIN_RULES_DOCS} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 hover:text-fg-2">
            {SG.docsOrigin}
            <ExternalLink className="size-3" />
          </a>
          <a href={CLOUDFLARE_TUNNEL_DOCS} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 hover:text-fg-2">
            {SG.docsTunnel}
            <ExternalLink className="size-3" />
          </a>
        </div>
      </div>
    </Panel>
  )
}

export function ShareGuide({
  open,
  listenAddr,
  hubPlatform,
  shareUrl,
  onClose,
}: {
  open: boolean
  listenAddr?: string
  hubPlatform?: string
  shareUrl?: string
  onClose: () => void
}) {
  const G = t.settings.account.share.guide
  const [mode, setMode] = useState<ShareGuideMode>('direct')
  const [pickedPlatform, setPickedPlatform] = useState<Platform | null>(null)
  const auto = hubPlatformToOS(hubPlatform, typeof navigator !== 'undefined' ? navigator.userAgent : '')
  const platform = pickedPlatform ?? auto.platform
  const hub = parseHubListenAddr(listenAddr)
  const { host, isExample } = resolveShareHost(shareUrl)

  const modes: { id: ShareGuideMode; name: string; tag: string; desc: string }[] = [
    { id: 'direct', name: G.directName, tag: G.directTag, desc: G.directDesc },
    { id: 'tunnel', name: G.tunnelName, tag: G.tunnelTag, desc: G.tunnelDesc },
  ]

  return (
    <Panel open={open} onClose={onClose} wide title={G.title} subtitle={G.subtitle}>
      <div className="space-y-5" data-share-guide={mode}>
        {/* 先让用户选接法：公网直连 vs Tunnel */}
        <div>
          <div className="mb-2 text-xs font-medium text-fg-3">{G.pickLabel}</div>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2" role="radiogroup" aria-label={G.pickLabel}>
            {modes.map((m) => {
              const active = mode === m.id
              return (
                <button
                  key={m.id}
                  type="button"
                  role="radio"
                  aria-checked={active}
                  data-guide-mode={m.id}
                  onClick={() => setMode(m.id)}
                  className={cx(
                    'flex flex-col items-start rounded-xl border p-3 text-left transition-colors',
                    active ? 'border-accent bg-accent-soft/50' : 'border-line bg-surface hover:border-line-strong hover:bg-hover/60',
                  )}
                >
                  <div className="flex w-full items-center gap-2">
                    <span className={cx('text-sm font-semibold', active ? 'text-accent' : 'text-fg')}>{m.name}</span>
                    <span className="ml-auto flex size-4 shrink-0 items-center justify-center rounded-full border border-line-strong">
                      {active && <Check className="size-3 text-accent" strokeWidth={2.5} />}
                    </span>
                  </div>
                  <div className="mt-0.5 text-xs font-medium text-fg-2">{m.tag}</div>
                  <p className="mt-1 text-xs leading-relaxed text-fg-3">{m.desc}</p>
                </button>
              )
            })}
          </div>
        </div>

        {/* 本机 Hub 实际监听地址 / 端口 */}
        {mode === 'direct' ? (
          <CopyValueBox
            label={G.hubPortLabel}
            value={hub.port}
            hint={hub.loopbackOnly ? G.hubPortHintLoopback(hub.raw) : G.hubPortHint(hub.raw)}
            warn={hub.loopbackOnly}
          />
        ) : (
          <CopyValueBox label={G.hubAddrLabel} value={hub.localUrl} hint={G.hubAddrHint(hub.raw)} />
        )}

        {isExample && <Note>{G.exampleHostNote(host)}</Note>}

        {mode === 'direct' ? (
          <ol className="space-y-5 text-sm text-fg-2">
            <Step n={1} title={G.direct.step1Title}>
              <p className="text-[13px] leading-relaxed text-fg-2">{G.direct.step1Body}</p>
              <Note>{G.direct.step1Note}</Note>
            </Step>

            <Step n={2} title={G.direct.step2Title}>
              <p className="text-[13px] leading-relaxed text-fg-2">{G.direct.step2Body(host, hub.port)}</p>
              <Note>{G.direct.step2Note}</Note>
            </Step>

            <Step n={3} title={G.direct.step3Title}>
              <p className="text-[13px] leading-relaxed text-fg-2">{G.direct.step3Body}</p>
              <ul className="list-disc space-y-1.5 pl-4 text-[13px] leading-relaxed text-fg-2">
                <li>{G.direct.step3Strict}</li>
                <li>{G.direct.step3Flexible}</li>
              </ul>
            </Step>

            <Step n={4} title={G.direct.step4Title}>
              <p className="text-[13px] leading-relaxed text-fg-2">{G.direct.step4Body}</p>
              <a
                href={CLOUDFLARE_IPS_URL}
                target="_blank"
                rel="noreferrer"
                className="inline-flex items-center gap-1 text-[13px] text-accent hover:underline"
              >
                {G.direct.step4Link}
                <ExternalLink className="size-3.5" />
              </a>
              <Note warn>{G.direct.step4Warn}</Note>
            </Step>

            <Step n={5} title={G.finalTitle}>
              <p className="text-[13px] leading-relaxed text-fg-2">{G.finalBody(host)}</p>
              <Note>{G.finalCheck}</Note>
            </Step>
          </ol>
        ) : (
          <div className="space-y-4">
            <HubPlatformBar
              platform={platform}
              detected={auto.detected}
              overridden={pickedPlatform !== null}
              onChange={setPickedPlatform}
            />

            <ol className="space-y-5 text-sm text-fg-2">
              <Step n={1} title={G.tunnel.step1Title}>
                <p className="text-[13px] leading-relaxed text-fg-2">{G.tunnel.step1Body}</p>
                <CommandBlock cmd={installCloudflaredCmd(platform)} />
                {platform === 'linux' && <Note>{G.tunnel.step1LinuxNote}</Note>}
                {platform === 'windows' && <Note>{G.tunnel.step1WinNote}</Note>}
              </Step>

              <Step n={2} title={G.tunnel.step2Title}>
                <p className="text-[13px] leading-relaxed text-fg-2">{G.tunnel.step2Body}</p>
                <CommandBlock cmd={tunnelLoginCreateCmd()} />
                <Note>{G.tunnel.step2Note}</Note>
              </Step>

              <Step n={3} title={G.tunnel.step3Title}>
                <p className="text-[13px] leading-relaxed text-fg-2">{G.tunnel.step3Route}</p>
                <CommandBlock cmd={tunnelRouteCmd(host)} />
                <p className="text-[13px] leading-relaxed text-fg-2">{G.tunnel.step3Config(tunnelConfigPath(platform))}</p>
                <CommandBlock cmd={tunnelConfigYml(platform, host, hub.localUrl)} />
                <Note>{G.tunnel.step3Note}</Note>
              </Step>

              <Step n={4} title={G.tunnel.step4Title}>
                <p className="text-[13px] leading-relaxed text-fg-2">{G.tunnel.step4Body}</p>
                <CommandBlock cmd={tunnelRunCmd()} />
                <p className="text-[13px] leading-relaxed text-fg-2">{G.tunnel.step4Service}</p>
                <CommandBlock cmd={tunnelServiceCmd(platform)} />
              </Step>

              <Step n={5} title={G.finalTitle}>
                <p className="text-[13px] leading-relaxed text-fg-2">{G.finalBody(host)}</p>
                <Note>{G.finalCheck}</Note>
              </Step>
            </ol>
          </div>
        )}

        {/* 注意事项 */}
        <div className="rounded-xl border border-line bg-sunken/70 p-3.5" data-share-guide-notices="">
          <div className="mb-2 flex items-center gap-1.5 text-xs font-semibold text-fg">
            <TriangleAlert className="size-3.5 text-wait" />
            <span>{G.noticesTitle}</span>
          </div>
          <ul className="list-disc space-y-1.5 pl-4 text-xs leading-relaxed text-fg-2">
            <li>{G.noticeLimit}</li>
            <li>{G.noticeCache}</li>
            <li>{G.noticeIsolate}</li>
          </ul>
        </div>

        {/* 核对日期与官方文档链接 */}
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5 border-t border-line pt-3 text-xs text-fg-3">
          <span>{G.verified(CLOUDFLARE_DOCS_VERIFIED)}</span>
          <a href={CLOUDFLARE_ORIGIN_RULES_DOCS} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 hover:text-fg-2">
            {G.docsOrigin}
            <ExternalLink className="size-3" />
          </a>
          <a href={CLOUDFLARE_TUNNEL_DOCS} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 hover:text-fg-2">
            {G.docsTunnel}
            <ExternalLink className="size-3" />
          </a>
        </div>
      </div>
    </Panel>
  )
}
