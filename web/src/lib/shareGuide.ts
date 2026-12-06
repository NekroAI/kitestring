// 分享地址 Cloudflare 配置教程（R-635）：解析本机 Hub 实际监听地址，生成两条路径的命令与配置模板。
// 官方文档核对日期：2026-12-06（Cloudflare Tunnel CLI 与 Origin Rules / SSL）。
import type { Platform } from './deviceGuide'

export type ShareGuideMode = 'direct' | 'tunnel'

export const CLOUDFLARE_DOCS_VERIFIED = '2026-12-06'
export const CLOUDFLARE_IPS_URL = 'https://www.cloudflare.com/ips'
export const CLOUDFLARE_TUNNEL_DOCS = 'https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/'
export const CLOUDFLARE_ORIGIN_RULES_DOCS = 'https://developers.cloudflare.com/rules/origin-rules/'

export const DEFAULT_SHARE_HOST = 'share.example.com'
export const DEFAULT_HUB_LISTEN_ADDR = '0.0.0.0:7310'
export const TUNNEL_NAME = 'kitestring-share'

export type HubEndpoint = {
  raw: string
  localUrl: string
  port: string
  fromServer: boolean
  loopbackOnly: boolean
}

function isLoopbackHost(host: string): boolean {
  const h = host.toLowerCase()
  return h === 'localhost' || h.endsWith('.localhost') || h === '::1' || /^127\./.test(h)
}

// parseHubListenAddr：把 Hub 实际监听地址（如 0.0.0.0:7310、[]:7310、127.0.0.1:8080）转成本机可连的 URL 和端口。
export function parseHubListenAddr(listenAddr?: string | null): HubEndpoint {
  const trimmed = (listenAddr ?? '').trim()
  const fromServer = trimmed !== ''
  const raw = fromServer ? trimmed : DEFAULT_HUB_LISTEN_ADDR

  let host = ''
  let port = '7310'

  if (raw.startsWith('[')) {
    const close = raw.indexOf(']')
    if (close > 0) {
      host = raw.slice(1, close)
      const rest = raw.slice(close + 1)
      if (rest.startsWith(':') && rest.length > 1) port = rest.slice(1)
    }
  } else {
    const colon = raw.lastIndexOf(':')
    if (colon >= 0) {
      host = raw.slice(0, colon)
      const p = raw.slice(colon + 1)
      if (p) port = p
    } else if (raw) {
      host = raw
    }
  }

  const wildcard = host === '' || host === '0.0.0.0' || host === '::' || host === '*'
  const targetHost = wildcard ? '127.0.0.1' : host.includes(':') ? `[${host}]` : host
  return {
    raw,
    localUrl: `http://${targetHost}:${port}`,
    port,
    fromServer,
    loopbackOnly: !wildcard && isLoopbackHost(host),
  }
}

// resolveShareHost：如果设置里已经填了合法域名，直接带入命令示例；否则用保留示例域名 share.example.com。
export function resolveShareHost(shareUrl?: string | null): { host: string; isExample: boolean } {
  const trimmed = (shareUrl ?? '').trim()
  if (!trimmed) return { host: DEFAULT_SHARE_HOST, isExample: true }
  try {
    const u = new URL(/^https?:\/\//i.test(trimmed) ? trimmed : `https://${trimmed}`)
    if (u.hostname && u.hostname.includes('.')) {
      return { host: u.hostname, isExample: false }
    }
  } catch {
    // 非法输入时退回示例域名
  }
  return { host: DEFAULT_SHARE_HOST, isExample: true }
}

// installCloudflaredCmd：对照 Cloudflare 官方下载文档（2026-12-06）。
export function installCloudflaredCmd(p: Platform): string {
  if (p === 'mac') return 'brew install cloudflared'
  if (p === 'windows') return 'winget install --id Cloudflare.cloudflared'
  return [
    'sudo mkdir -p --mode=0755 /usr/share/keyrings',
    'curl -fsSL https://pkg.cloudflare.com/cloudflare-main.gpg | sudo tee /usr/share/keyrings/cloudflare-main.gpg >/dev/null',
    "echo 'deb [signed-by=/usr/share/keyrings/cloudflare-main.gpg] https://pkg.cloudflare.com/cloudflared any main' | sudo tee /etc/apt/sources.list.d/cloudflared.list",
    'sudo apt-get update && sudo apt-get install -y cloudflared',
  ].join('\n')
}

export function tunnelLoginCreateCmd(): string {
  return `cloudflared tunnel login\ncloudflared tunnel create ${TUNNEL_NAME}`
}

export function tunnelRouteCmd(host: string): string {
  return `cloudflared tunnel route dns ${TUNNEL_NAME} ${host}`
}

export function tunnelConfigPath(p: Platform): string {
  return p === 'windows' ? '%USERPROFILE%\\.cloudflared\\config.yml' : '~/.cloudflared/config.yml'
}

export function tunnelConfigYml(p: Platform, host: string, localUrl: string): string {
  const credPath =
    p === 'windows'
      ? 'C:\\Users\\<用户名>\\.cloudflared\\<Tunnel-ID>.json'
      : p === 'mac'
        ? '/Users/<用户名>/.cloudflared/<Tunnel-ID>.json'
        : '/home/<用户名>/.cloudflared/<Tunnel-ID>.json'
  return [
    'tunnel: <Tunnel-ID>',
    `credentials-file: ${credPath}`,
    'ingress:',
    `  - hostname: ${host}`,
    `    service: ${localUrl}`,
    '  - service: http_status:404',
  ].join('\n')
}

export function tunnelRunCmd(): string {
  return `cloudflared tunnel run ${TUNNEL_NAME}`
}

export function tunnelServiceCmd(p: Platform): string {
  return p === 'windows' ? 'cloudflared service install' : 'sudo cloudflared service install'
}
