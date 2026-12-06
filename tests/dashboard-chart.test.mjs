import { test } from 'node:test'
import assert from 'node:assert/strict'
import { dashboardDomain, dashboardPeriods, trafficBucketLabel, trafficBuckets, sparkSamples } from '../web/src/dashboard-chart.ts'

test('dashboard calendar uses UTC+8 and bounded requested ranges', () => {
  const now = Date.parse('2026-11-10T01:00:00Z') / 1000
  const days = dashboardDomain('7d', now)
  assert.equal(new Date(days.end * 1000).toISOString(), '2026-11-09T16:00:00.000Z')
  assert.equal(days.end - days.start, 6 * 86400)
  assert.equal(dashboardDomain('30d', now).end - dashboardDomain('30d', now).start, 29 * 86400)
  const hours = dashboardDomain('24h', now)
  assert.equal(hours.end - hours.start, 23 * 3600)
})

test('traffic series keep missing hours distinct from measured idle zeroes', () => {
  const now = Date.parse('2026-11-10T04:00:00Z') / 1000
  const buckets = trafficBuckets([
    { at: now, rx: 3, tx: 4 }, { at: now - 7200, rx: null, tx: 0 }, { at: now - 3600 * 25, rx: 8, tx: 9 },
  ], '24h', now)
  assert.equal(buckets.length, 24)
  assert.deepEqual(buckets.slice(-3), [
    { at: now - 7200, rx: null, tx: 0 },
    { at: now - 3600, rx: null, tx: null },
    { at: now, rx: 3, tx: 4 },
  ])
  const days = trafficBuckets([], '7d', now)
  assert.equal(days.length, 7)
  assert.ok(days.every(point => point.rx === null && point.tx === null))
})

test('hourly and daily volumes belong to individual buckets', () => {
  assert.equal(dashboardPeriods['1h'].unit, 'mbps')
  const now = Date.parse('2026-12-03T16:00:00Z') / 1000
  for (const period of ['24h', '7d', '30d']) {
    const {unit, step} = dashboardPeriods[period]
    assert.equal(unit, 'bytes')
    const points = [
      { at: now - step, rx: 2 ** 32, tx: 500 },
      { at: now, rx: 0, tx: 15 },
    ]
    assert.deepEqual(trafficBuckets(points, period, now).slice(-2), points)
  }
})

test('axes and tooltip headings describe minute, hour and calendar-day buckets in UTC+8', () => {
  const beforeMidnight = Date.parse('2026-12-31T15:00:00Z') / 1000
  const midnight = beforeMidnight + 3600
  assert.deepEqual(trafficBucketLabel('24h', beforeMidnight, false), {axis: '23时', heading: '2026年12月31日 23时至24时'})
  assert.deepEqual(trafficBucketLabel('24h', midnight, true), {axis: '00时', heading: '2027年1月1日 00时至01时（统计中）'})
  for (const period of ['7d', '30d']) {
    assert.deepEqual(trafficBucketLabel(period, midnight - 86400, false), {axis: '12月31日', heading: '2026年12月31日 · 当日累计'})
    assert.deepEqual(trafficBucketLabel(period, midnight, true), {axis: '1月1日', heading: '2027年1月1日 · 当日累计（统计中）'})
  }
  assert.deepEqual(trafficBucketLabel('1h', midnight + 120, true), {axis: '00:02', heading: '01/01 00:02'})
})

test('the last hour contains 60 minute buckets including the current minute across midnight', () => {
  const now = Date.parse('2026-11-10T16:03:45.600Z') / 1000
  const end = Date.parse('2026-11-10T16:03:00Z') / 1000
  const start = end - 59 * 60
  assert.deepEqual(dashboardDomain('1h', now), { start, end, step: 60 })
  const series = trafficBuckets([
    { at: start - 60, rx: 9, tx: 9 },
    { at: start, rx: 1, tx: 2 },
    { at: end, rx: 0, tx: 4 },
  ], '1h', now)
  assert.equal(series.length, 60)
  assert.deepEqual(series[0], { at: start, rx: 1, tx: 2 })
  assert.deepEqual(series.at(-2), { at: end - 60, rx: null, tx: null })
  assert.deepEqual(series.at(-1), { at: end, rx: 0, tx: 4 })
})

test('spark lines retain gaps and reserve a readable scale for flat and percentage series', () => {
  assert.deepEqual(sparkSamples([Infinity, -1, null]), { samples: [null, null, null], min: 0, max: 1 })
  assert.deepEqual(sparkSamples([0, 0]), { samples: [0, 0], min: -1, max: 1 })
  assert.deepEqual(sparkSamples([20, null, 130], true), { samples: [20, null, 100], min: 0, max: 100 })
})
