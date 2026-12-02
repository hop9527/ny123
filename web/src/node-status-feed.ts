// Live data of the node status page. The page pulls the inventory over
// /api/v1/admin/node-status/ws: it sends "pull", the panel answers with the
// same JSON as GET /api/v1/admin/node-status, and the next pull follows one
// interval after the answer. While the socket is unavailable the page polls
// with GET and reconnects with backoff. Nothing is fetched while the tab is
// hidden.
import { onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { api, type StatusNode } from './api'

export type FeedMode = 'connecting' | 'socket' | 'polling'

const connectTimeout = 8000 // a socket that does not open in time is given up
const answerTimeout = 15000 // a pull without an answer ends the socket
// The panel closes a socket that is silent for 120 s; with a longer refresh
// interval the page says it is still there between pulls.
const keepaliveInterval = 50000
const maxBackoff = 60000

export function useStatusFeed(intervals: () => { foreground: number; background: number }) {
  const nodes = shallowRef<StatusNode[]>([])
  const loaded = ref(false)
  const error = ref('')
  const mode = ref<FeedMode>('connecting')
  const updated = ref(0)
  const paused = ref(typeof document !== 'undefined' && document.hidden)

  let socket: WebSocket | undefined
  let open = false, waiting = false, polling = false, disposed = false
  // again: fresh data was asked for while a fetch was in flight, which may
  // have read the database before the change the caller wants to see.
  let again = false
  let failures = 0
  let pullTimer: ReturnType<typeof setTimeout> | undefined
  let answerTimer: ReturnType<typeof setTimeout> | undefined
  let pollTimer: ReturnType<typeof setTimeout> | undefined
  let reconnectTimer: ReturnType<typeof setTimeout> | undefined
  let keepaliveTimer: ReturnType<typeof setInterval> | undefined

  const delay = () => document.hasFocus() ? intervals().foreground : intervals().background

  function accept(data: unknown) {
    if (Array.isArray(data)) {
      nodes.value = data as StatusNode[]
      loaded.value = true
      error.value = ''
      updated.value = Date.now()
    } else if (data && typeof data === 'object' && typeof (data as { error?: unknown }).error === 'string') {
      error.value = (data as { error: string }).error
    }
  }

  function connect() {
    if (disposed || socket || document.hidden) return
    clearTimeout(reconnectTimer)
    const scheme = location.protocol === 'https:' ? 'wss:' : 'ws:'
    let ws: WebSocket
    try {
      ws = new WebSocket(`${scheme}//${location.host}/api/v1/admin/node-status/ws`)
    } catch {
      mode.value = 'polling'
      if (!polling && pollTimer === undefined) void poll()
      return
    }
    socket = ws
    const giveUp = setTimeout(() => ws.close(), connectTimeout)
    ws.onopen = () => {
      clearTimeout(giveUp)
      if (socket !== ws) return
      open = true
      mode.value = 'socket'
      clearTimeout(pollTimer)
      pollTimer = undefined
      clearInterval(keepaliveTimer)
      keepaliveTimer = setInterval(() => { if (open && socket === ws && !document.hidden) ws.send('ping') }, keepaliveInterval)
      pull()
    }
    ws.onmessage = event => {
      if (socket !== ws || typeof event.data !== 'string') return
      waiting = false
      // Only a socket that answers counts as working: one that a proxy
      // accepts and drops keeps backing off.
      failures = 0
      clearTimeout(answerTimer)
      try { accept(JSON.parse(event.data)) } catch { /* not JSON: ignore */ }
      if (again) {
        again = false
        pull()
      } else schedulePull()
    }
    ws.onclose = () => {
      clearTimeout(giveUp)
      if (socket !== ws) return
      socket = undefined
      // A pending refresh is kept: the poll in flight or about to start
      // answers it.
      open = waiting = false
      clearTimeout(pullTimer)
      clearTimeout(answerTimer)
      clearInterval(keepaliveTimer)
      if (disposed) return
      mode.value = 'polling'
      if (!polling && pollTimer === undefined) void poll()
      if (!document.hidden) {
        const backoff = Math.min(maxBackoff, 1000 * 2 ** Math.min(failures, 6))
        failures++
        reconnectTimer = setTimeout(connect, backoff * (0.8 + Math.random() * 0.4))
      }
    }
  }

  function pull() {
    clearTimeout(pullTimer)
    if (!open || waiting || document.hidden || !socket) return
    waiting = true
    // This pull answers a refresh asked for until now.
    again = false
    socket.send('pull')
    const current = socket
    answerTimer = setTimeout(() => current.close(), answerTimeout)
  }

  function schedulePull() {
    clearTimeout(pullTimer)
    if (open && !document.hidden) pullTimer = setTimeout(pull, delay())
  }

  async function poll() {
    clearTimeout(pollTimer)
    pollTimer = undefined
    if (open || polling || disposed || document.hidden) return
    polling = true
    again = false
    try {
      accept(await api<StatusNode[]>('admin/node-status'))
    } catch (e) {
      error.value = (e as Error).message
    } finally {
      polling = false
      // A refresh asked for while the socket pull is waiting is that pull's.
      if (!open && !disposed && !document.hidden) {
        pollTimer = setTimeout(poll, again ? 0 : delay())
        again = false
      }
    }
  }

  // refresh asks for fresh data now, or right after the fetch in flight.
  function refresh() {
    if (open) {
      if (waiting) again = true
      else pull()
    } else if (polling) again = true
    else void poll()
  }

  function visibility() {
    paused.value = document.hidden
    if (document.hidden) {
      clearTimeout(pullTimer)
      clearTimeout(pollTimer)
      pollTimer = undefined
      return
    }
    if (open) {
      pull()
      return
    }
    failures = 0
    connect()
    if (!polling) void poll()
  }

  // The interval follows window focus; reschedule the next fetch.
  function focusChanged() {
    if (document.hidden) return
    if (open) {
      if (!waiting) schedulePull()
    } else if (!polling) {
      clearTimeout(pollTimer)
      pollTimer = setTimeout(poll, delay())
    }
  }

  // New intervals apply to the fetch already scheduled too.
  watch(() => { const v = intervals(); return `${v.foreground}/${v.background}` }, focusChanged)

  onMounted(() => {
    document.addEventListener('visibilitychange', visibility)
    window.addEventListener('focus', focusChanged)
    window.addEventListener('blur', focusChanged)
    if (document.hidden) return
    connect()
  })
  onBeforeUnmount(() => {
    disposed = true
    document.removeEventListener('visibilitychange', visibility)
    window.removeEventListener('focus', focusChanged)
    window.removeEventListener('blur', focusChanged)
    for (const timer of [pullTimer, answerTimer, pollTimer, reconnectTimer]) clearTimeout(timer)
    clearInterval(keepaliveTimer)
    socket?.close()
    socket = undefined
  })
  return { nodes, loaded, error, mode, updated, paused, refresh }
}
