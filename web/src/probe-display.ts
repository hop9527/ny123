import { bytes, type Probe, type ProbeNode } from './api'

export function ready(node: ProbeNode, flag: keyof Probe) {
  return node.online && node.enabled && !!node.metrics?.[flag]
}

export function statusText(node: ProbeNode) {
  if (!node.enabled) return '维护中'
  return node.online ? '在线' : '离线'
}

export function decimal(value = 0) {
  return value.toFixed(2)
}

export function traffic(node: ProbeNode, value = 0) {
  return node.traffic_ready ? bytes(value) : '—'
}

export function uptime(node: ProbeNode, now: number) {
  if (!node.uptime_ready) return '—'
  const age = node.online && node.updated_at ? Math.max(0, Math.floor((now - Date.parse(node.updated_at)) / 1000)) : 0
  const seconds = (node.uptime_seconds || 0) + age
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${Math.floor(seconds / 86400)} 天 ${pad(Math.floor(seconds % 86400 / 3600))}:${pad(Math.floor(seconds % 3600 / 60))}:${pad(seconds % 60)}`
}
