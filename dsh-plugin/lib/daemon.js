// 访问本机 ks daemon 的客户端。插件不读 Hub 凭证，也不直连 Hub：
// 所有事件、待命和工具调用都走 daemon 已有的接口，和 ks hook / ks mcp 是同一条路。
//
// 传输层：
//   - macOS / Linux：连接 $KS_HOME/daemon.sock（unix socket）；
//   - Windows：Node/libuv 的 socketPath 不支持 Go 创建的 AF_UNIX 文件，改读 $KS_HOME/daemon.http.json
//     通过仅限本机 127.0.0.1 的带 Bearer 令牌 HTTP 通道访问；daemon 重启换端口/令牌时自动重读恢复。
import { readFileSync } from 'node:fs'
import http from 'node:http'
import os from 'node:os'
import path from 'node:path'

// ksHome 与 daemon.Home() 的规则保持一致：KS_HOME 优先，其次 KITESTRING_HOME，否则 ~/.kitestring。
export function ksHome() {
  return process.env.KS_HOME || process.env.KITESTRING_HOME || path.join(os.homedir(), '.kitestring')
}

export function defaultSocketPath() {
  return path.join(ksHome(), 'daemon.sock')
}

export function defaultHttpBridgePath() {
  return path.join(ksHome(), 'daemon.http.json')
}

function isLoopbackHost(hostname) {
  const h = String(hostname || '')
    .toLowerCase()
    .replace(/^\[|\]$/g, '')
  return h === '127.0.0.1' || h === '::1' || h === 'localhost'
}

function isNamedPipe(p) {
  return typeof p === 'string' && /^\\\\[.?]\\pipe\\/i.test(p)
}

export class DaemonClient {
  constructor({ socketPath, httpBridgePath = defaultHttpBridgePath(), platform = process.platform, logger } = {}) {
    this.platform = platform
    this.explicitSocket = typeof socketPath === 'string' && socketPath.trim() !== ''
    this.socketPath = this.explicitSocket ? socketPath : defaultSocketPath()
    this.httpBridgePath = httpBridgePath
    this.logger = logger
    this._bridge = null
  }

  useHttpBridge() {
    if (this.platform === 'win32') return !isNamedPipe(this.socketPath)
    return !this.explicitSocket && this._forceBridge === true
  }

  loadBridge(forceReload = false) {
    if (!forceReload && this._bridge) return this._bridge
    let raw
    try {
      raw = readFileSync(this.httpBridgePath, 'utf8')
    } catch (error) {
      this._bridge = null
      throw new Error(`未找到本机后台服务通道文件（${this.httpBridgePath}）：${error.message}`)
    }
    let parsed
    try {
      parsed = JSON.parse(raw)
    } catch {
      this._bridge = null
      throw new Error(`本机后台服务通道文件格式无效：${this.httpBridgePath}`)
    }
    let url
    try {
      url = new URL(String(parsed?.url ?? ''))
    } catch {
      this._bridge = null
      throw new Error(`本机后台服务通道地址无效：${this.httpBridgePath}`)
    }
    if (url.protocol !== 'http:' || !isLoopbackHost(url.hostname)) {
      this._bridge = null
      throw new Error(`本机后台服务通道必须指向本机回环地址：${url.origin}`)
    }
    const token = typeof parsed?.token === 'string' ? parsed.token.trim() : ''
    if (!token) {
      this._bridge = null
      throw new Error(`本机后台服务通道缺少访问令牌：${this.httpBridgePath}`)
    }
    this._bridge = { origin: url.origin, token }
    return this._bridge
  }

  _sendOnce(reqOpts, payload, { timeoutMs = 5000 } = {}) {
    return new Promise((resolve, reject) => {
      const req = http.request(reqOpts, (res) => {
        let text = ''
        res.setEncoding('utf8')
        res.on('data', (chunk) => {
          text += chunk
        })
        res.on('end', () => {
          if (res.statusCode === 401) {
            const err = new Error('daemon 通道令牌已失效（HTTP 401）')
            err.statusCode = 401
            reject(err)
            return
          }
          if (res.statusCode && res.statusCode >= 400) {
            const err = new Error(`daemon 请求失败（HTTP ${res.statusCode}）：${text.slice(0, 200)}`)
            err.statusCode = res.statusCode
            reject(err)
            return
          }
          if (res.statusCode === 204 || text.trim() === '') {
            resolve({})
            return
          }
          try {
            resolve(JSON.parse(text))
          } catch {
            reject(new Error(`daemon 返回了非 JSON（HTTP ${res.statusCode}）：${text.slice(0, 200)}`))
          }
        })
      })
      if (timeoutMs > 0) {
        req.setTimeout(timeoutMs, () => req.destroy(new Error(`daemon 请求超时（${reqOpts.method} ${reqOpts.path}）`)))
      }
      req.on('error', reject)
      if (payload !== undefined) req.write(payload)
      req.end()
    })
  }

  // request 发一个 HTTP 请求到本机 daemon（Unix socket 或 Windows 回环 HTTP 通道）。body 为 undefined 时不带请求体。
  async request(method, urlPath, body, { signal, timeoutMs = 5000 } = {}) {
    const payload = body === undefined ? undefined : JSON.stringify(body)
    const baseHeaders = payload === undefined ? {} : { 'content-type': 'application/json', 'content-length': Buffer.byteLength(payload) }

    if (!this.useHttpBridge()) {
      return this._sendOnce(
        {
          socketPath: this.socketPath,
          path: urlPath,
          method,
          headers: baseHeaders,
          signal,
        },
        payload,
        { timeoutMs },
      )
    }

    const sendWithBridge = (bridge) => {
      const u = new URL(urlPath, bridge.origin)
      return this._sendOnce(
        {
          protocol: u.protocol,
          hostname: u.hostname,
          port: u.port,
          path: u.pathname + u.search,
          method,
          headers: { ...baseHeaders, authorization: `Bearer ${bridge.token}` },
          signal,
        },
        payload,
        { timeoutMs },
      )
    }

    const first = this.loadBridge(false)
    try {
      return await sendWithBridge(first)
    } catch (error) {
      if (signal?.aborted) throw error
      const retryable = error?.statusCode === 401 || ['ECONNREFUSED', 'ECONNRESET', 'EPIPE'].includes(error?.code)
      if (!retryable) throw error
      this._bridge = null
      let reloaded
      try {
        reloaded = this.loadBridge(true)
      } catch {
        throw error
      }
      if (reloaded.origin === first.origin && reloaded.token === first.token && error?.statusCode !== 401) {
        throw error
      }
      return sendWithBridge(reloaded)
    }
  }

  // hook 上报一条事件，返回要注入模型上下文的文字（通常为空）。
  async hook(payload, options) {
    const res = await this.request('POST', '/hook', { tool: 'dsh', ppid: 0, payload }, options)
    return typeof res?.context === 'string' ? res.context : ''
  }

  // wait 以插件身份挂起等待（via=plugin）。daemon 侧只把这类请求当作 DSH 的待命，不拦截模型自己跑的 ks wait。
  // instance 是 Host 的“进程号@启动时间”：同一会话开在两个 Host 时，daemon 据此让较早的那个直接返回 stale（R-251）。
  wait({ sessionKey, instance, timeoutMs, signal }) {
    const q = new URLSearchParams({ session_key: sessionKey, via: 'plugin', timeout: `${Math.max(1, Math.floor(timeoutMs / 1000))}s` })
    if (instance) q.set('instance', instance)
    // 客户端比 daemon 的上限再多等一点，避免两端同时到期时把正常超时误判成连接错误。
    return this.request('GET', `/wait?${q.toString()}`, undefined, { signal, timeoutMs: timeoutMs + 60_000 })
  }

  // status 用于插件启动时判断 daemon 是否在线（只做诊断，失败不阻塞）。
  status() {
    return this.request('GET', '/status', undefined, { timeoutMs: 2000 })
  }

  // instance 向本机 daemon 查询指定 PID 规范化的进程实例标识（"<pid>@<lstart>"），用于无 ps 的平台（Windows 等）。
  async instance(pid = process.pid) {
    const res = await this.request('GET', `/instance?pid=${encodeURIComponent(String(pid))}`, undefined, { timeoutMs: 2000 })
    return typeof res?.instance === 'string' ? res.instance : ''
  }

  // usage 上报一次模型回复的 token 用量（绝对值）。daemon 按分钟累加，随原有批次送到 Hub。
  // agentId 是子代理的会话 ID（主线程为空）：子代理的用量记在根会话名下（R-251）。
  usage({ sessionKey, agentId, model, at, input, cacheRead, cacheWrite, output, requests }) {
    return this.request(
      'POST',
      '/usage',
      {
        session_key: sessionKey,
        ...(agentId ? { agent_id: agentId } : {}),
        model,
        at,
        input,
        cache_read: cacheRead,
        cache_write: cacheWrite,
        output,
        requests,
      },
      { timeoutMs: 3000 },
    )
  }
}
