import type { Node } from './api'
import { isSourceVersion, shortVersion } from './source-version'

// A node is one logical host made of several machines. The node list shows
// values summed or compared across those machines, never one machine's state.
export type NodeListItem = Node

function reportedVersions(node: NodeListItem): [string, number][] {
  const versions: [string, number][] = []
  for (const [version, count] of Object.entries(node.agent_versions ?? {})) {
    if (version !== '') versions.push([version, count])
  }
  return versions
}

export function nodeVersionLabel(node: NodeListItem): string {
  const versions = reportedVersions(node)
  if (!versions.length) return '未知版本'
  if (versions.length === 1) return shortVersion(versions[0][0])
  const servers = versions.reduce((total, [, count]) => total + count, 0)
  return `混合版本 · ${servers} 台`
}

export function nodeVersionTitle(node: NodeListItem): string {
  const versions = reportedVersions(node)
  if (!versions.length) return '尚未有服务器上报版本'
  return versions.map(([version, count]) => `${version} × ${count}`).join(' | ')
}

export function nodeSupportsSourceUpdate(node: NodeListItem): boolean {
  const versions = reportedVersions(node)
  if (node.agent_versions) return versions.some(([version]) => isSourceVersion(version))
  return node.update_supported && isSourceVersion(node.agent_version)
}

export function nodeUpdateNote(node: NodeListItem): { text: string; danger: boolean } | null {
  const summary = node.update_summary
  if (!summary) {
    return node.bound && !nodeSupportsSourceUpdate(node) ? { text: '需首次接入源码更新', danger: false } : null
  }
  if (summary.failed) {
    return { text: `${summary.failed} 台更新失败${summary.error ? '：' + summary.error : ''}`, danger: true }
  }
  if (summary.running) return { text: `更新中 ${summary.running} 台`, danger: false }
  if (summary.stale) return { text: '更新结果未确认', danger: false }
  if (summary.queued) return { text: `等待更新 ${summary.queued} 台`, danger: false }
  if (summary.completed) return { text: '已更新', danger: false }
  return null
}

export function nodeSyncLabel(node: NodeListItem): string {
  if (node.server_sync_errors) return node.server_sync_errors
  const total = node.bound_server_count ?? 0
  if (!total) return '待接入'
  const synced = node.synced_server_count ?? 0
  return synced >= total ? '已同步' : `已同步 ${synced} / ${total}`
}

export function nodeSyncHint(node: NodeListItem): string {
  const total = node.bound_server_count ?? 0
  if (!total) return '还没有服务器接入本节点'
  const synced = node.synced_server_count ?? 0
  return `${synced} / ${total} 台服务器已应用最新配置`
}

export function nodeHasOtherVersion(node: NodeListItem, target: string): boolean {
  const versions = reportedVersions(node)
  if (!versions.length) return true
  return versions.some(([version]) => version !== target)
}
