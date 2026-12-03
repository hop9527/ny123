import test from 'node:test'
import assert from 'node:assert/strict'

// A Storage stand-in: stored keys are own properties, as in browsers.
class MemoryStorage {
  getItem(key) { return Object.hasOwn(this, key) ? this[key] : null }
  setItem(key, value) { this[key] = String(value) }
  removeItem(key) { delete this[key] }
}
const storage = new MemoryStorage()
Object.defineProperty(globalThis, 'localStorage', { value: storage, configurable: true })

const { clearPrefs, inSavedOrder, loadPrefs, moveItem, savePrefs, serverSubtitle, serverTitle, shortStamp, snapshotPrefs, sortServers, terminalHint, uptimeText } = await import('../web/src/node-status.ts')

const server = (id, extra = {}) => ({ id, name: `server-${id}`, hostname: '', enabled: true, online: true, bound: true, terminal: false,
  reported_ipv4: '', reported_ipv6: '', peer_ip: '', boot_time: null, ...extra })
const ids = list => list.map(s => s.id)

test('sorting keeps servers without the value last in both directions', () => {
  const list = [
    server(1, { hostname: 'edge-10', reported_ipv4: '203.0.113.10', reported_ipv6: '2001:db8::10', boot_time: '2026-11-20T00:00:00Z' }),
    server(2, { hostname: 'edge-9', reported_ipv4: '203.0.113.9', boot_time: '2026-12-01T00:00:00Z' }),
    server(3, { hostname: 'Edge-1', reported_ipv6: '2001:db8::1' }),
    server(4, { reported_ipv4: '10.0.0.300', reported_ipv6: '::1' }),
  ]
  assert.deepEqual(ids(sortServers(list, 'default', false)), [1, 2, 3, 4])
  assert.deepEqual(ids(sortServers(list, 'default', true)), [4, 3, 2, 1])
  assert.deepEqual(ids(sortServers(list, 'ipv4', false)), [2, 1, 3, 4])
  assert.deepEqual(ids(sortServers(list, 'ipv4', true)), [1, 2, 3, 4])
  assert.deepEqual(ids(sortServers(list, 'ipv6', false)), [4, 3, 1, 2])
  assert.deepEqual(ids(sortServers(list, 'ipv6', true)), [1, 3, 4, 2])
  assert.deepEqual(ids(sortServers(list, 'boot', false)), [1, 2, 3, 4])
  assert.deepEqual(ids(sortServers(list, 'boot', true)), [2, 1, 3, 4])
  // Host names compare naturally and fall back to the server name.
  assert.deepEqual(ids(sortServers(list, 'hostname', false)), [3, 2, 1, 4])
  assert.deepEqual(ids(list), [1, 2, 3, 4], 'the input order is kept')
})

test('manual order follows the saved IDs and puts new servers last', () => {
  const list = [server(1), server(2), server(3), server(4)]
  assert.deepEqual(ids(sortServers(list, 'manual', true, [3, 99, 1])), [3, 1, 2, 4])
  assert.deepEqual(moveItem(list, 3, 0), [4, 1, 2, 3])
  assert.deepEqual(moveItem(list, 0, 2), [2, 3, 1, 4])
  assert.deepEqual(moveItem(list, 0, 9), [1, 2, 3, 4])
})

test('a saved node order survives inventory changes and is independent of member order', () => {
  clearPrefs()
  const nodes = [{ id: 8 }, { id: 40 }, { id: 15 }]
  const nodeOrder = moveItem(nodes, 2, 0)
  savePrefs({ ...loadPrefs(), nodeOrder, order: { 15: [37, 15] } })
  const saved = loadPrefs()
  assert.deepEqual(saved.order, { 15: [37, 15] })
  assert.deepEqual(ids(inSavedOrder([{ id: 5 }, { id: 40 }, { id: 15 }, { id: 16 }], saved.nodeOrder)), [15, 40, 5, 16])
  storage.setItem('nekopass.status.nodeOrder', '[15, "invalid"]')
  assert.deepEqual(loadPrefs().nodeOrder, [])
  clearPrefs()
})

test('titles follow the chosen priority and fall back to the name', () => {
  const s = server(7, { hostname: 'hk-7', reported_ipv6: '2001:db8::7', peer_ip: '198.51.100.7' })
  assert.equal(serverTitle(s, 'name'), 'server-7')
  assert.equal(serverTitle(s, 'hostname'), 'hk-7')
  assert.equal(serverTitle(s, 'ip'), '2001:db8::7')
  assert.equal(serverTitle(s, 'note', '备用'), '备用')
  assert.equal(serverTitle(s, 'note', ''), 'server-7')
  assert.equal(serverTitle(server(8), 'ip'), 'server-8')
  assert.equal(serverSubtitle(s, 'hk-7'), 'server-7')
  assert.equal(serverSubtitle(s, 'server-7'), 'hk-7')
  assert.equal(serverSubtitle(server(9, { hostname: 'server-9' }), 'server-9'), '')
})

test('a terminal that cannot open says why', () => {
  assert.equal(terminalHint(server(1, { terminal: true })), '')
  assert.equal(terminalHint(server(1, { enabled: false })), '服务器已停用，无法打开终端')
  assert.equal(terminalHint(server(1, { online: false })), '服务器离线，无法打开终端')
  assert.equal(terminalHint(server(1)), '未启用终端：请在服务器上重新运行升级命令')
})

test('times are shown in UTC+8', () => {
  const now = Date.parse('2026-12-02T10:00:00Z') // 18:00 in UTC+8
  assert.equal(shortStamp('2026-12-02T09:58:07Z', now), '17:58:07')
  assert.equal(shortStamp('2026-12-01T16:30:00Z', now), '00:30:00')
  assert.equal(shortStamp('2026-12-01T15:30:00Z', now), '12/01 23:30:00')
  assert.equal(shortStamp(null, now), '—')
  assert.equal(uptimeText(server(1, { boot_time: '2026-11-30T08:30:00Z' }), now), '2 天 1 小时')
  assert.equal(uptimeText(server(1, { boot_time: '2026-12-02T09:15:00Z' }), now), '45 分')
  assert.equal(uptimeText(server(1), now), '—')
})

test('preferences are validated, stored only when changed and cleared completely', () => {
  clearPrefs()
  const defaults = loadPrefs()
  assert.deepEqual(defaults, { view: 'cards', node: 0, sort: 'default', desc: false, title: 'name', foreground: 2000, background: 10000, nodeOrder: [], order: {}, notes: {} })
  savePrefs(defaults)
  assert.deepEqual(Object.keys(storage), [], 'defaults are not stored')
  savePrefs({ ...defaults, view: 'table', sort: 'manual', desc: true, foreground: 1500, order: { 10: [3, 1] }, notes: { 22: '备用' } })
  assert.deepEqual(Object.keys(storage).sort(), ['nekopass.status.desc', 'nekopass.status.foreground', 'nekopass.status.notes', 'nekopass.status.order', 'nekopass.status.sort', 'nekopass.status.view'])
  assert.deepEqual(loadPrefs(), { ...defaults, view: 'table', sort: 'manual', desc: true, foreground: 1500, order: { 10: [3, 1] }, notes: { 22: '备用' } })
  // Edited or stale values fall back to the defaults.
  storage.setItem('nekopass.status.view', 'grid')
  storage.setItem('nekopass.status.sort', '__proto__')
  storage.setItem('nekopass.status.node', '-4')
  storage.setItem('nekopass.status.foreground', '10')
  storage.setItem('nekopass.status.background', '1e9')
  storage.setItem('nekopass.status.order', '{"10":[1,"x"],"abc":[1],"12":[5,6]}')
  storage.setItem('nekopass.status.notes', '{"22":"ok","23":"","24":7}')
  storage.setItem('nekopass.status.title', '{')
  const repaired = loadPrefs()
  assert.deepEqual(repaired, { ...defaults, desc: true, order: { 12: [5, 6] }, notes: { 22: 'ok' } })
  storage.setItem('unrelated', 'kept')
  clearPrefs()
  assert.deepEqual(Object.keys(storage), ['unrelated'])
})

test('IPv6 addresses sort by value, not by digit runs', () => {
  const list = ['2409:8a00::1', '240e:1::1', '2408:8000::1', '2A01:4F8::1', '2400:cb00::1'].map((ip, i) => server(i + 1, { reported_ipv6: ip }))
  const order = sortServers(list, 'ipv6', false).map(s => s.reported_ipv6)
  assert.deepEqual(order, ['2400:cb00::1', '2408:8000::1', '2409:8a00::1', '240e:1::1', '2A01:4F8::1'])
  assert.deepEqual(sortServers(list, 'ipv6', true).map(s => s.reported_ipv6), [...order].reverse())
})

test('saving in one tab keeps notes and orders saved in another', () => {
  clearPrefs()
  // Two tabs load the same preferences.
  const a = loadPrefs(), b = loadPrefs()
  let lastA = snapshotPrefs(a), lastB = snapshotPrefs(b)
  // Tab A adds a note and an order.
  a.notes = { 22: '备用线路' }
  a.order = { 10: [3, 1] }
  lastA = savePrefs(a, lastA)
  // Tab B, still holding no notes, changes only the view.
  b.view = 'table'
  lastB = savePrefs(b, lastB)
  assert.deepEqual(loadPrefs().notes, { 22: '备用线路' }, 'note from the other tab kept')
  assert.deepEqual(loadPrefs().order, { 10: [3, 1] }, 'order from the other tab kept')
  assert.equal(loadPrefs().view, 'table')
  // Tab B then adds its own note: both notes are stored.
  b.notes = { 23: '主线路' }
  lastB = savePrefs(b, lastB)
  assert.deepEqual(loadPrefs().notes, { 22: '备用线路', 23: '主线路' })
  // Tab A removes its note: only that one goes.
  a.notes = {}
  savePrefs(a, lastA)
  assert.deepEqual(loadPrefs().notes, { 23: '主线路' })
  clearPrefs()
})
