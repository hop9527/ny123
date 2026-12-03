import { test } from 'node:test'
import assert from 'node:assert/strict'
import { dashboardDomain, trafficBuckets, sparkSamples } from '../web/src/dashboard-chart.ts'

test('dashboard calendar uses UTC+8 and bounded requested ranges', () => {
  const now = Date.parse('2026-11-10T01:00:00Z') / 1000
  const days = dashboardDomain('7d', now)
  assert.equal(new Date(days.end * 1000).toISOString(), '2026-11-09T16:00:00.000Z')
  assert.equal(days.end - days.start, 6 * 86400)
  assert.equal(dashboardDomain('30d', now).end - dashboardDomain('30d', now).start, 29 * 86400)
  const hours = dashboardDomain('24h', now)
  assert.equal(hours.end - hours.start, 86400)
})

test('traffic series keep missing hours distinct from measured idle zeroes', () => {
  const now = Date.parse('2026-11-10T04:00:00Z') / 1000
  const buckets = trafficBuckets([
    { at: now, rx: 3, tx: 4 }, { at: now - 7200, rx: null, tx: 0 }, { at: now - 3600 * 25, rx: 8, tx: 9 },
  ], '24h', now)
  assert.equal(buckets.length, 25)
  assert.deepEqual(buckets.slice(-3), [
    { at: now - 7200, rx: null, tx: 0 },
    { at: now - 3600, rx: null, tx: null },
    { at: now, rx: 3, tx: 4 },
  ])
  const days = trafficBuckets([], '7d', now)
  assert.equal(days.length, 7)
  assert.ok(days.every(point => point.rx === null && point.tx === null))
})

test('spark lines retain gaps and reserve a readable scale for flat and percentage series', () => {
  assert.deepEqual(sparkSamples([Infinity, -1, null]), { samples: [null, null, null], min: 0, max: 1 })
  assert.deepEqual(sparkSamples([0, 0]), { samples: [0, 0], min: -1, max: 1 })
  assert.deepEqual(sparkSamples([20, null, 130], true), { samples: [20, null, 100], min: 0, max: 100 })
})
