// Shared helpers of the administrator's node status page: preferences kept in
// this browser, sorting, titles and display formatting. Type imports only, so
// tests can load it with node --experimental-strip-types.
import type { Probe, StatusNode, StatusServer, StatusUpdate } from './api'

export const prefPrefix = 'nekopass.status.'
export type ViewMode = 'cards' | 'table'
export type TitleMode = 'name' | 'hostname' | 'note' | 'ip'

export const viewLabels: Record<ViewMode, string> = { cards: '卡片', table: '表格' }
export const titleLabels: Record<TitleMode, string> = { name: '服务器名称', hostname: '主机名', note: '本地备注', ip: '出口 IP' }
// Refresh intervals in milliseconds. Foreground: the window has focus;
// background: visible without focus. A hidden tab does not refresh.
export const intervalLimits = {
  foreground: { min: 1000, max: 600000, fallback: 2000 },
  background: { min: 1000, max: 3600000, fallback: 10000 },
}
export const noteLimit = 200

export type StatusPrefs = {
  view: ViewMode
  node: number // 0: all nodes
  title: TitleMode
  foreground: number
  background: number
  nodeOrder: number[] // manual order of node groups
  order: Record<string, number[]> // manual order of server IDs per node
  notes: Record<string, string> // per server ID
}

function read(key: string): string | null {
  try { return localStorage.getItem(prefPrefix + key) } catch { return null }
}
function write(key: string, value: string | null) {
  try {
    if (value === null) localStorage.removeItem(prefPrefix + key)
    else localStorage.setItem(prefPrefix + key, value)
  } catch { /* storage unavailable: preferences last for this page */ }
}
function readJSON(key: string): unknown {
  try { return JSON.parse(read(key) ?? 'null') } catch { return null }
}
function choice<T extends string>(value: string | null, options: Record<T, string>, fallback: T): T {
  return value !== null && Object.hasOwn(options, value) ? value as T : fallback
}
function interval(value: string | null, limits: { min: number; max: number; fallback: number }) {
  const n = Number(value)
  return value !== null && Number.isInteger(n) && n >= limits.min && n <= limits.max ? n : limits.fallback
}
function record<T>(value: unknown, valid: (v: unknown) => v is T): Record<string, T> {
  const out: Record<string, T> = {}
  if (value && typeof value === 'object' && !Array.isArray(value)) {
    for (const [key, v] of Object.entries(value)) if (/^[1-9]\d*$/.test(key) && valid(v)) out[key] = v
  }
  return out
}
const isOrder = (v: unknown): v is number[] => Array.isArray(v) && v.every(id => Number.isSafeInteger(id) && id > 0)
const isNote = (v: unknown): v is string => typeof v === 'string' && v.trim() !== '' && v.length <= noteLimit

export function loadPrefs(): StatusPrefs {
  const node = Number(read('node'))
  const nodeOrder = readJSON('nodeOrder')
  return {
    view: choice<ViewMode>(read('view'), viewLabels, 'cards'),
    node: Number.isSafeInteger(node) && node > 0 ? node : 0,
    title: choice<TitleMode>(read('title'), titleLabels, 'name'),
    foreground: interval(read('foreground'), intervalLimits.foreground),
    background: interval(read('background'), intervalLimits.background),
    nodeOrder: isOrder(nodeOrder) ? nodeOrder : [],
    order: record(readJSON('order'), isOrder),
    notes: record(readJSON('notes'), isNote),
  }
}

function encode(value: StatusPrefs[keyof StatusPrefs]) {
  return typeof value === 'object' ? JSON.stringify(value) : String(value)
}

// The stored form of each preference; null for a default value.
export type PrefsSnapshot = Record<keyof StatusPrefs, string | null>

export function snapshotPrefs(p: StatusPrefs): PrefsSnapshot {
  const defaults: StatusPrefs = { view: 'cards', node: 0, title: 'name', nodeOrder: [], order: {}, notes: {},
    foreground: intervalLimits.foreground.fallback, background: intervalLimits.background.fallback }
  const out = {} as PrefsSnapshot
  for (const key of Object.keys(defaults) as (keyof StatusPrefs)[]) {
    const value = encode(p[key])
    out[key] = value === encode(defaults[key]) ? null : value
  }
  return out
}

// savePrefs stores what changed since last, the snapshot this page last
// loaded or saved, and returns the new snapshot. Another tab may have changed
// the stored values meanwhile: keys this page did not change are left alone,
// and notes and manual orders get only this page's per-entry changes.
export function savePrefs(p: StatusPrefs, last: PrefsSnapshot = snapshotPrefs(loadPrefs())): PrefsSnapshot {
  const next = snapshotPrefs(p)
  for (const key of Object.keys(next) as (keyof StatusPrefs)[]) {
    if (next[key] === last[key]) continue
    if (key === 'notes' || key === 'order') {
      const before = (JSON.parse(last[key] ?? '{}') ?? {}) as Record<string, unknown>
      const after = p[key] as Record<string, unknown>
      const stored: Record<string, unknown> = key === 'notes' ? record(readJSON(key), isNote) : record(readJSON(key), isOrder)
      for (const id of new Set([...Object.keys(before), ...Object.keys(after)])) {
        if (JSON.stringify(before[id]) === JSON.stringify(after[id])) continue
        if (after[id] === undefined) delete stored[id]
        else stored[id] = after[id]
      }
      write(key, Object.keys(stored).length ? JSON.stringify(stored) : null)
    } else {
      write(key, next[key])
    }
  }
  return next
}

// clearPrefs removes everything this page stored in the browser.
export function clearPrefs() {
  try {
    for (const key of Object.keys(localStorage)) if (key.startsWith(prefPrefix)) localStorage.removeItem(key)
  } catch { /* nothing stored */ }
}

export function exitIP(s: StatusServer) {
  return s.reported_ipv4 || s.reported_ipv6 || s.peer_ip || ''
}

// A matching node keeps all its members, including an empty node.
export function matchingServers(node: StatusNode, keyword: string): StatusServer[] | undefined {
  if (!keyword || node.name.toLowerCase().includes(keyword)) return node.servers
  const matches = node.servers.filter(s =>
    [s.name, s.hostname, s.reported_ipv4, s.reported_ipv6, s.peer_ip, s.public_address, s.tunnel_public_host]
      .some(value => value?.toLowerCase().includes(keyword)))
  return matches.length ? matches : undefined
}

export function serverTitle(s: StatusServer, mode: TitleMode, note = '') {
  const value = mode === 'hostname' ? s.hostname : mode === 'note' ? note : mode === 'ip' ? exitIP(s) : s.name
  return value || s.name
}

// The second line under a title: the name when the title shows something
// else, otherwise the host name if it differs.
export function serverSubtitle(s: StatusServer, title: string) {
  if (title !== s.name) return s.name
  return s.hostname && s.hostname !== s.name ? s.hostname : ''
}

function bootKey(s: StatusServer) {
  const t = s.boot_time ? Date.parse(s.boot_time) : NaN
  return Number.isNaN(t) ? undefined : t
}

// Keep the incoming order for any IDs added since the last manual move.
export function inSavedOrder<T extends { id: number }>(items: T[], order: number[]): T[] {
  if (!order.length) return items.slice()
  const rank = new Map(order.map((id, index) => [id, index]))
  return items.slice().sort((a, b) => (rank.get(a.id) ?? order.length) - (rank.get(b.id) ?? order.length))
}

// Reorder the visible items in their existing slots, leaving filtered-out items in place.
export function moveItem(shown: { id: number }[], from: number, to: number, all = shown): number[] {
  const ids = shown.map(s => s.id)
  if (from < 0 || from >= ids.length || to < 0 || to >= ids.length) return all.map(s => s.id)
  const [id] = ids.splice(from, 1)
  ids.splice(to, 0, id)
  if (all.length === shown.length) return ids
  const visible = new Set(ids)
  let index = 0
  return all.map(s => visible.has(s.id) ? ids[index++] : s.id)
}

export function stateText(s: StatusServer) {
  if (!s.enabled) return '已停用'
  if (!s.bound) return '待对接'
  return s.online ? '在线' : '离线'
}

export function stateClass(s: StatusServer) {
  if (!s.enabled || !s.bound) return 'muted'
  return s.online ? 'online' : 'offline'
}

// terminalHint explains why a terminal cannot be opened ('' when it can).
export function terminalHint(s: StatusServer) {
  if (s.terminal) return ''
  if (!s.enabled) return '服务器已停用，无法打开终端'
  if (!s.online) return '服务器离线，无法打开终端'
  return '未启用终端：请在服务器上重新运行升级命令'
}

export function terminalURL(nodeID: number, serverID: number) {
  return `/admin/nodes/${nodeID}/servers/${serverID}/terminal`
}

export const updateStates: Record<string, string> = { queued: '等待升级', running: '升级中', completed: '已升级', failed: '升级失败', unconfirmed: '升级结果未确认' }

export function updateText(u: StatusUpdate | null) {
  if (!u) return ''
  return (updateStates[u.state] ?? u.state) + (u.error ? `：${u.error}` : '')
}

export function updating(s: StatusServer) {
  return s.update_status?.state === 'queued' || s.update_status?.state === 'running'
}

const number = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 2 })
const rateNumber = new Intl.NumberFormat('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
const clock = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' })

export function num(v?: number) {
  return number.format(v ?? 0)
}

const rateUnits = [
  { unit: 'Tbps', mbps: 1e6 },
  { unit: 'Gbps', mbps: 1000 },
  { unit: 'Mbps', mbps: 1 },
  { unit: 'kbps', mbps: 1e-3 },
  { unit: 'bps', mbps: 1e-6 },
]

export function bandwidthParts(mbps: number | null) {
  if (mbps === null || !Number.isFinite(mbps) || mbps < 0) return { value: '—', unit: '' }
  if (mbps === 0) return { value: rateNumber.format(0), unit: 'Mbps' }
  const scale = rateUnits.find(scale => mbps >= scale.mbps) ?? rateUnits[rateUnits.length - 1]
  return { value: rateNumber.format(mbps / scale.mbps), unit: scale.unit }
}

export function bandwidthText(mbps: number | null) {
  const { value, unit } = bandwidthParts(mbps)
  return unit ? `${value} ${unit}` : value
}

// sampleBandwidth is the rate of the server's network interfaces, which
// includes every other program on the server.
export function sampleBandwidth(metrics: StatusServer['metrics'], direction: 'tx_mbps' | 'rx_mbps') {
  // A valid network sample omits a direction when its rate is zero.
  return bandwidthText(metrics?.network_ready ? metrics[direction] ?? 0 : null)
}

export type ForwardDirection = 'upload' | 'download'

// forwardedRate is how fast a server relays its rules' and tunnels' payload,
// in Mbps, or null before the server reports it. Upload is what clients send
// toward their targets, download what comes back to them.
export function forwardedRate(metrics: Probe | null | undefined, direction: ForwardDirection) {
  if (!metrics?.forwarded_ready) return null
  // A valid sample omits a direction when its rate is zero.
  return (direction === 'upload' ? metrics.forwarded_upload_mbps : metrics.forwarded_download_mbps) ?? 0
}

export function forwardedBandwidth(metrics: Probe | null | undefined, direction: ForwardDirection) {
  return bandwidthText(forwardedRate(metrics, direction))
}

export function percentOf(used?: number, total?: number) {
  return total ? Math.max(0, Math.min(100, (used ?? 0) / total * 100)) : 0
}

export function stamp(value: string | null | undefined) {
  return value ? clock.format(new Date(value)) : '—'
}

const day = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit' })
const time = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' })

// shortStamp is the time of day for today (UTC+8), else month, day and time.
export function shortStamp(value: string | null | undefined, now = Date.now()) {
  if (!value) return '—'
  const at = new Date(value)
  return day.format(at) === day.format(now) ? time.format(at) : `${day.format(at)} ${time.format(at)}`
}

export function duration(seconds = 0) {
  const days = Math.floor(seconds / 86400), hours = Math.floor(seconds % 86400 / 3600), minutes = Math.floor(seconds % 3600 / 60)
  return days ? `${days} 天 ${hours} 小时` : hours ? `${hours} 小时 ${minutes} 分` : `${minutes} 分`
}

// uptimeText counts from the boot time, so it keeps running between samples.
export function uptimeText(s: StatusServer, now = Date.now()) {
  const boot = bootKey(s)
  return boot === undefined ? '—' : duration(Math.max(0, Math.floor((now - boot) / 1000)))
}

export function level(percent: number) {
  return percent > 90 ? 'danger' : percent > 80 ? 'warning' : 'normal'
}

export type StatusRow = { server: StatusServer; title: string; subtitle: string; note: string }

// useReorder drives HTML5 dragging between the servers of one node; a drop
// moves the dragged server to the target's place.
export function useReorder(move: (node: number, from: number, to: number) => void) {
  let from: { node: number; index: number } | undefined
  return {
    start(node: number, index: number, e: DragEvent) {
      from = { node, index }
      if (e.dataTransfer) {
        e.dataTransfer.effectAllowed = 'move'
        e.dataTransfer.setData('text/plain', String(index))
      }
    },
    over(node: number, e: DragEvent) {
      if (from?.node !== node) return
      e.preventDefault()
      if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
    },
    drop(node: number, index: number, e: DragEvent) {
      if (from?.node === node) {
        e.preventDefault()
        if (from.index !== index) move(node, from.index, index)
      }
      from = undefined
    },
    end() { from = undefined },
  }
}
