export const targetBalanceLabels: Record<string, string> = {
  random: '随机',
  round_robin: '轮询',
  least_connections: '最少连接',
  ip_hash: '源 IP 哈希（ip_hash）',
}

export const exitBalanceLabels: Record<string, string> = {
  least_connections: '加权最少连接',
  round_robin: '加权轮询',
  random: '加权随机',
  ip_hash: '源 IP 哈希（ip_hash）',
}
