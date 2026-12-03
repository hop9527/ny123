export const dashboardPeriods = {
  '1h':  { label: '近1小时', step: 60, count: 60, unit: 'mbps', caption: '每分钟平均速率' },
  '24h': { label: '24 小时', step: 3600, count: 24, unit: 'bytes', caption: '每小时累计流量' },
  '7d':  { label: '7 天', step: 86400, count: 7, unit: 'bytes', caption: '每日累计流量' },
  '30d': { label: '30 天', step: 86400, count: 30, unit: 'bytes', caption: '每日累计流量' },
} as const

export type DashboardPeriod = keyof typeof dashboardPeriods
export type TrafficPoint = { at: number; rx: number | null; tx: number | null }

const utc8 = 8 * 3600

export function dashboardDomain(period: DashboardPeriod, now: number) {
  const { step, count } = dashboardPeriods[period]
  const end = Math.floor((now + utc8) / step) * step - utc8
  return { start: end - (count - 1) * step, end, step }
}

// Labels use the same UTC+8 calendar as the buckets, regardless of the browser's timezone.
export function trafficBucketLabel(period: DashboardPeriod, at: number, current: boolean) {
  const date = new Date((at + utc8) * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  const hour = date.getUTCHours(), month = date.getUTCMonth() + 1, day = date.getUTCDate()
  if (period === '1h') {
    const axis = `${pad(hour)}:${pad(date.getUTCMinutes())}`
    return { axis, heading: `${pad(month)}/${pad(day)} ${axis}` }
  }
  const shortDate = `${month}月${day}日`
  const fullDate = `${date.getUTCFullYear()}年${shortDate}`
  const pending = current ? '（统计中）' : ''
  if (period === '24h') {
    const axis = `${pad(hour)}时`
    return { axis, heading: `${fullDate} ${axis}至${pad(hour + 1)}时${pending}` }
  }
  return { axis: shortDate, heading: `${fullDate} · 当日累计${pending}` }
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
