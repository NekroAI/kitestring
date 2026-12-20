// DSH 设备检测与接入状态解析（纯逻辑模块，供「设置 → 设备」与「设置 → Harness → DSH」共用）。
import type { Device } from '../api/client'

export type DshDeviceState =
  | 'connected'
  | 'not_connected'
  | 'not_initialized'
  | 'not_installed'
  | 'old_daemon'
  | 'offline'
  | 'unknown'

export type DshDeviceStatus = {
  state: DshDeviceState
  version: string
  profiles: string[]
  connected: string[]
  pending: string[]
  needsUpdate: boolean
}

export function dshToolOf(d: Pick<Device, 'tools'>) {
  return (d.tools ?? []).find((x) => x.tool === 'dsh')
}

export function evalDshDevice(d: Pick<Device, 'online' | 'revoked' | 'supports_dsh_bridge' | 'tools'>): DshDeviceStatus {
  const info = dshToolOf(d)
  const version = info?.version?.trim() ?? ''
  const profiles = [...(info?.dsh_profiles ?? [])]
  const connected = [...(info?.dsh_connected_profiles ?? [])]
  const connectedSet = new Set(connected)
  const pending = profiles.filter((p) => !connectedSet.has(p))

  if (!d.online) {
    return { state: 'offline', version, profiles, connected, pending, needsUpdate: false }
  }
  if (!d.supports_dsh_bridge && !info) {
    return { state: 'old_daemon', version, profiles, connected, pending, needsUpdate: true }
  }
  if (!info) {
    return { state: 'unknown', version, profiles, connected, pending, needsUpdate: false }
  }
  if (!info.installed) {
    return { state: 'not_installed', version, profiles, connected, pending, needsUpdate: false }
  }
  if (profiles.length === 0) {
    return { state: 'not_initialized', version, profiles, connected, pending, needsUpdate: false }
  }
  if (connected.length > 0) {
    return { state: 'connected', version, profiles, connected, pending, needsUpdate: false }
  }
  return { state: 'not_connected', version, profiles, connected, pending, needsUpdate: false }
}

export function dshStatusTone(state: DshDeviceState): 'run' | 'wait' | 'neutral' {
  if (state === 'connected') return 'run'
  if (state === 'not_connected' || state === 'not_initialized' || state === 'old_daemon') return 'wait'
  return 'neutral'
}
