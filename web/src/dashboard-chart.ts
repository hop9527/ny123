export type DashboardPeriod = '24h' | '7d' | '30d'
export type TrafficPoint = { at: number; rx: number | null; tx: number | null }

export function dashboardDomain(period: DashboardPeriod, now: number) {
  const step = period === '24h' ? 3600 : 86400
  const end = period === '24h' ? Math.floor(now / step) * step : Math.floor((now + 28800) / step) * step - 28800
  return { start: end - (period === '24h' ? 24 : period === '7d' ? 6 : 29) * step, end, step }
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
