// 访问地址配置教程（R-635）：解析本机 Hub 实际监听地址与运行设备系统，生成对外地址与分享地址的各路径命令和配置模板。
// 官方文档核对日期：2026-12-06（Cloudflare Tunnel CLI、Origin Rules / SSL、Caddy / Nginx 反向代理）。
import type { Platform } from './deviceGuide'

export type ShareGuideMode = 'direct' | 'tunnel'
export type PublicGuideMode = 'proxy' | 'tunnel' | 'direct'
export type ProxyTool = 'caddy' | 'nginx'

export const CLOUDFLARE_DOCS_VERIFIED = '2026-12-06'
export const CLOUDFLARE_IPS_URL = 'https://www.cloudflare.com/ips'
export const CLOUDFLARE_TUNNEL_DOCS = 'https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/'
export const CLOUDFLARE_ORIGIN_RULES_DOCS = 'https://developers.cloudflare.com/rules/origin-rules/'

export const DEFAULT_SHARE_HOST = 'share.example.com'
export const DEFAULT_PUBLIC_HOST = 'ks.example.com'
export const DEFAULT_HUB_LISTEN_ADDR = '0.0.0.0:7310'
export const TUNNEL_NAME = 'kitestring-share'
export const PUBLIC_TUNNEL_NAME = 'kitestring-hub'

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

function fallbackPlatform(ua: string): Platform {
  if (/Windows/i.test(ua)) return 'windows'
  return /Mac|iPhone|iPad/i.test(ua) ? 'mac' : 'linux'
}

// hubPlatformToOS：优先按 Hub 返回的 runtime.GOOS（darwin / linux / windows）自动选中运行 Hub 的设备系统，
// 旧版 Hub 未返回该字段时再按浏览器 UA 兜底。
export function hubPlatformToOS(hubPlatform?: string | null, ua = ''): { platform: Platform; detected: boolean } {
  const p = (hubPlatform ?? '').trim().toLowerCase()
  if (p === 'darwin' || p === 'mac' || p === 'macos') return { platform: 'mac', detected: true }
  if (p === 'windows') return { platform: 'windows', detected: true }
  if (p === 'linux') return { platform: 'linux', detected: true }
  return { platform: fallbackPlatform(ua), detected: false }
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

export function resolveGuideHost(rawUrl?: string | null, fallback = DEFAULT_SHARE_HOST): { host: string; isExample: boolean } {
  const trimmed = (rawUrl ?? '').trim()
  if (!trimmed) return { host: fallback, isExample: true }
  try {
    const u = new URL(/^https?:\/\//i.test(trimmed) ? trimmed : `https://${trimmed}`)
    if (u.hostname && u.hostname.includes('.')) {
      return { host: u.hostname, isExample: false }
    }
  } catch {
    // 非法输入时退回示例域名
  }
  return { host: fallback, isExample: true }
}

// resolveShareHost：如果设置里已经填了合法域名，直接带入命令示例；否则用保留示例域名 share.example.com。
export function resolveShareHost(shareUrl?: string | null): { host: string; isExample: boolean } {
  return resolveGuideHost(shareUrl, DEFAULT_SHARE_HOST)
}

export function resolvePublicHost(publicUrl?: string | null): { host: string; isExample: boolean } {
  return resolveGuideHost(publicUrl, DEFAULT_PUBLIC_HOST)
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

export function tunnelLoginCreateCmd(tunnelName = TUNNEL_NAME): string {
  return `cloudflared tunnel login\ncloudflared tunnel create ${tunnelName}`
}

export function tunnelRouteCmd(host: string, tunnelName = TUNNEL_NAME): string {
  return `cloudflared tunnel route dns ${tunnelName} ${host}`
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

export function tunnelRunCmd(tunnelName = TUNNEL_NAME): string {
  return `cloudflared tunnel run ${tunnelName}`
}

export function tunnelServiceCmd(p: Platform): string {
  return p === 'windows' ? 'cloudflared service install' : 'sudo cloudflared service install'
}

export function caddyConfigSnippet(host: string, localUrl: string): string {
  return [`${host} {`, `  reverse_proxy ${localUrl}`, '}'].join('\n')
}

export function nginxConfigSnippet(host: string, localUrl: string): string {
  return [
    'server {',
    '  listen 443 ssl http2;',
    `  server_name ${host};`,
    '  # ssl_certificate 与 ssl_certificate_key 按证书实际路径填写',
    '  client_max_body_size 100m;',
    '',
    '  location / {',
    `    proxy_pass ${localUrl};`,
    '    proxy_http_version 1.1;',
    '    proxy_set_header Host $host;',
    '    proxy_set_header X-Real-IP $remote_addr;',
    '    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;',
    '    proxy_set_header X-Forwarded-Proto $scheme;',
    '    proxy_set_header Upgrade $http_upgrade;',
    '    proxy_set_header Connection "upgrade";',
    '    proxy_buffering off;',
    '    proxy_read_timeout 3600s;',
    '  }',
    '}',
  ].join('\n')
}
