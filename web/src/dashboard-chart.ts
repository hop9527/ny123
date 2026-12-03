export const dashboardPeriods = {
  '1h':  { label: '近1小时', step: 60, count: 60, unit: 'mbps', caption: '每分钟平均速率' },
  '24h': { label: '24 小时', step: 3600, count: 25, unit: 'mbps', caption: '小时采样平均速率' },
  '7d':  { label: '7 天', step: 86400, count: 7, unit: 'bytes', caption: '每日累计流量' },
  '30d': { label: '30 天', step: 86400, count: 30, unit: 'bytes', caption: '每日累计流量' },
} as const

export type DashboardPeriod = keyof typeof dashboardPeriods
export type TrafficPoint = { at: number; rx: number | null; tx: number | null }

export function dashboardDomain(period: DashboardPeriod, now: number) {
  const { step, count } = dashboardPeriods[period]
  const utc8 = 8 * 3600
  const end = Math.floor((now + utc8) / step) * step - utc8
  return { start: end - (count - 1) * step, end, step }
}

function sample(value: number | null | undefined) {
  return value != null && Number.isFinite(value) && value >= 0 ? value : null
}

export function trafficBuckets(points: TrafficPoint[], period: DashboardPeriod, now: number): TrafficPoint[] {
  const { start, end, step } = dashboardDomain(period, now)
  const byTime = new Map(points.map(point => [point.at, point]))
  const buckets: TrafficPoint[] = []
  for (let at = start; at <= end; at += step) {
    const point = byTime.get(at)
    buckets.push({ at, rx: sample(point?.rx), tx: sample(point?.tx) })
  }
  return buckets
}

export function sparkSamples(values: ReadonlyArray<number | null>, percentage = false) {
  const samples = values.map(value => {
    const valid = sample(value)
    return valid !== null && percentage ? Math.min(valid, 100) : valid
  })
  const measured = samples.filter((value): value is number => value !== null)
  let min = percentage || !measured.length ? 0 : Math.min(...measured)
  let max = percentage ? 100 : measured.length ? Math.max(...measured) : 1
  if (min === max) {
    min -= 1
    max += 1
  }
  return { samples, min, max }
}
