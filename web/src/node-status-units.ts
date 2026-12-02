import { bytes } from './api'

// capacity shows used and total bytes, or a dash without a total.
export function capacity(used?: number, total?: number) {
  return total ? `${bytes(used ?? 0)} / ${bytes(total)}` : '—'
}
