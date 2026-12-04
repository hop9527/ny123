// Administrator actions of the node status page that need confirmation:
// upgrading a server's node client and deleting offline servers.
import { h, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { api, APIError, type StatusNode, type StatusServer } from './api'
import { copyText } from './clipboard'
import { isSourceVersion, shortVersion, type UpdateInfo } from './source-version'
import { updating } from './node-status'

// upgradeBlocker says why the panel cannot upgrade a server now ('' if it can try).
export function upgradeBlocker(s: StatusServer) {
  if (!s.enabled) return '服务器已停用'
  if (!s.online) return '服务器离线，请上线后升级'
  if (updating(s)) return '升级进行中'
  return ''
}

// A server that cannot take source updates is upgraded by running the
// upgrade command on it once.
export function needsCommand(s: StatusServer) {
  return !s.update_supported || !isSourceVersion(s.agent_version)
}

function failed(e: unknown) {
  // ElMessageBox rejects with 'cancel' or 'close' when dismissed.
  if (e instanceof Error) ElMessage.error(e.message)
}

export function useServerActions(refresh: () => void, title: (s: StatusServer) => string) {
  const busy = ref(0) // server or node ID with an action in progress
  let release: { info: UpdateInfo; at: number } | undefined

  // The node client version to install: the panel's own build, once the
  // panel runs the published release (POST .../update requires both).
  async function panelVersion() {
    if (!release || Date.now() - release.at > 60000) release = { info: await api<UpdateInfo>('admin/updates'), at: Date.now() }
    const { info } = release
    if (info.latest.version !== info.current_version) {
      release = undefined
      throw new Error('面板不是最新发布版本：请先在「系统设置 → 软件更新」更新面板，再升级节点端')
    }
    return info.current_version
  }

  async function showCommand(s: StatusServer) {
    const data = await api<{ command: string }>(`admin/nodes/${s.id}/upgrade-command`)
    await ElMessageBox.confirm(h('div', { class: 'status-command' }, [
      h('p', `服务器「${title(s)}」需要以 root 运行一次升级命令，之后可在面板中升级：`),
      h('code', data.command),
    ]), '在服务器上升级', { confirmButtonText: '复制命令', cancelButtonText: '关闭' })
    await copyText(data.command)
    ElMessage.success('升级命令已复制')
  }

  async function upgradeServer(s: StatusServer) {
    const blocker = upgradeBlocker(s)
    if (blocker) {
      ElMessage.warning(blocker)
      return
    }
    busy.value = s.id
    try {
      if (needsCommand(s)) {
        await showCommand(s)
        return
      }
      const target = await panelVersion()
      if (s.agent_version === target) {
        ElMessage.info('此服务器已是面板当前版本')
        return
      }
      await ElMessageBox.confirm(`将服务器「${title(s)}」的节点端升级到 ${shortVersion(target)} 并重启，现有转发连接可能中断。`, '升级节点端',
        { confirmButtonText: '升级', cancelButtonText: '取消', type: 'warning' })
      await api(`admin/nodes/${s.id}/update`, 'POST', { version: target })
      ElMessage.success('升级任务已提交')
      refresh()
    } catch (e) {
      failed(e)
    } finally {
      busy.value = 0
    }
  }

  // deleteServerHint says what removing this server does. The first server is
  // the node itself: another online machine takes over the node's identity, so
  // rules, quotas and tunnels keep working.
  function deleteServerHint(s: StatusServer) {
    return s.primary
      ? `删除首台服务器「${title(s)}」？它是节点本身，因此会把另一台在线服务器（ID 最小的那台）的机器身份搬进节点：节点 ID、规则、额度与隧道配置都不变，该服务器继续用原密钥工作。离线这台机器的记录随后删除，用量记录归档保留。`
      : `删除服务器「${title(s)}」？它的密钥随即失效，用量记录归档保留。若服务器上的 Agent 仍在运行，它会用对接命令作为新服务器重新加入本节点（已启用、权重 1）；要彻底移除，请先在服务器上卸载 Agent，或重置对接命令。`
  }

  async function removeServer(node: StatusNode, s: StatusServer) {
    if (!s.deletable) return
    busy.value = s.id
    try {
      await ElMessageBox.confirm(deleteServerHint(s), '删除服务器',
        { confirmButtonText: '删除', cancelButtonText: '取消', type: 'warning' })
      await api(`admin/nodes/${node.id}/servers/${s.id}`, 'DELETE', {})
      ElMessage.success('服务器已删除')
      refresh()
    } catch (e) {
      failed(e)
    } finally {
      busy.value = 0
    }
  }

  async function removeOffline(node: StatusNode) {
    const targets = node.servers.filter(s => s.deletable)
    if (!targets.length) return
    busy.value = node.id
    try {
      await ElMessageBox.confirm(`删除「${node.name}」的 ${targets.length} 台已停用或离线的服务器：${targets.map(title).join('、')}？它们的密钥随即失效，用量记录归档保留。若服务器上的 Agent 仍在运行，它会用对接命令作为新服务器重新加入本节点（已启用、权重 1）；要彻底移除，请先在服务器上卸载 Agent，或重置对接命令。`,
        '删除已停用或离线的服务器', { confirmButtonText: '全部删除', cancelButtonText: '取消', type: 'warning' })
      const errors: string[] = []
      for (const s of targets) {
        try {
          await api(`admin/nodes/${node.id}/servers/${s.id}`, 'DELETE', {})
        } catch (e) {
          errors.push(`${title(s)}：${(e as Error).message}`)
        }
      }
      report(targets.length - errors.length, errors)
      refresh()
    } catch (e) {
      failed(e)
    } finally {
      busy.value = 0
    }
  }

  // removeNode deletes a node whose servers are all stopped or gone. The
  // panel asks again when the node has usage history to keep, so the removal
  // of accounting is never silent.
  async function removeNode(node: StatusNode) {
    const gone = node.servers.filter(s => !s.enabled || !s.online)
    busy.value = node.id
    try {
      await ElMessageBox.confirm(`删除节点「${node.name}」及其 ${gone.length} 台已停用或离线的服务器（${gone.map(title).join('、')}）？它们的密钥随即失效，用量记录归档保留。若服务器上的 Agent 仍在运行，它会尝试用对接命令重新加入；要彻底移除，请先在服务器上卸载 Agent。`,
        '删除节点', { confirmButtonText: '删除节点', cancelButtonText: '取消', type: 'warning' })
      await deleteNode(node.id, false)
    } catch (e) {
      if (e instanceof APIError && e.code === 'node_delete_confirmation_required') {
        await confirmForcedDelete(node, e.message)
        return
      }
      failed(e)
    } finally {
      busy.value = 0
    }
  }

  // confirmForcedDelete is the second confirmation of a node that has traffic
  // and quota grants recorded against it.
  async function confirmForcedDelete(node: StatusNode, message: string) {
    try {
      await ElMessageBox.confirm(message, '节点有历史用量', { confirmButtonText: '仍要删除', cancelButtonText: '取消', type: 'warning' })
      await deleteNode(node.id, true)
    } catch (e) {
      failed(e)
    }
  }

  async function deleteNode(id: number, force: boolean) {
    await api(`admin/nodes/${id}${force ? '?force=true' : ''}`, 'DELETE', {})
    ElMessage.success('节点已删除')
    refresh()
  }

  function report(done: number, errors: string[]) {
    if (!errors.length) {
      ElMessage.success(`已删除 ${done} 台服务器`)
      return
    }
    void ElMessageBox.alert(h('ul', { class: 'status-errors' }, errors.map(e => h('li', e))), `${done} 台成功，${errors.length} 台失败`,
      { confirmButtonText: '知道了' }).catch(() => undefined)
  }

  return { busy, upgradeServer, removeServer, removeOffline, removeNode }
}
