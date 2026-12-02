<script setup lang="ts">
import { computed } from 'vue'
import { address, type Node, type NodeGroup } from './api'
import { exitBalanceLabels } from './balance'

const props = defineProps<{ nodes: Node[]; groups: NodeGroup[] }>()
defineEmits<{
  manage: [group?: NodeGroup]
  createServer: [group: NodeGroup]
  editServer: [node: Node]
  install: [nodeID: number]
}>()

const rows = computed(() => {
  const byID = new Map(props.nodes.map(node => [node.id, node]))
  return props.groups.map(group => {
    const servers = group.node_ids.map(id => byID.get(id)).filter((node): node is Node => !!node?.tunnel_exit_enabled)
    const roles = Object.fromEntries((group.members || []).map(member => [member.node_id, member.role]))
    return { id: group.id, group, servers, roles, online: servers.filter(node => node.online).length }
  })
})
const roleNames: Record<string, string> = { active: '正常出口', standby: '容灾备用', disabled: '不转发' }
</script>

<template>
  <section class="surface exit-server-groups">
    <div class="section-header">
      <strong>逻辑出口</strong>
      <el-button type="primary" @click="$emit('manage')">创建逻辑出口</el-button>
    </div>
    <div class="section-body">
      <p class="field-tip">一个节点组可对接多台出口服务器。规则选择该组后，入口按出口策略分配连接。</p>
      <el-table :data="rows" row-key="id" empty-text="暂无节点组">
        <el-table-column type="expand" width="40">
          <template #default="{ row }">
            <el-table :data="row.servers" class="bound-servers" row-key="id" empty-text="暂无出口服务器">
              <el-table-column prop="name" label="服务器" min-width="140" />
              <el-table-column label="隧道地址" min-width="200">
                <template #default="{ row: server }">{{ server.tunnel_public_host ? address(server.tunnel_public_host, server.tls?.public_port || server.tunnel_listen_port) : '未配置' }}</template>
              </el-table-column>
              <el-table-column label="出口职责" min-width="110">
                <template #default="{ row: server }">{{ roleNames[row.roles[server.id] || 'active'] }}</template>
              </el-table-column>
              <el-table-column label="状态" width="95">
                <template #default="{ row: server }">{{ !server.enabled ? '已停用' : server.online ? '在线' : server.bound ? '离线' : '待对接' }}</template>
              </el-table-column>
              <el-table-column label="操作" min-width="145">
                <template #default="{ row: server }">
                  <el-button link type="primary" @click="$emit('install', server.id)">安装命令</el-button>
                  <el-button link type="primary" @click="$emit('editServer', server)">编辑服务器</el-button>
                </template>
              </el-table-column>
            </el-table>
          </template>
        </el-table-column>
        <el-table-column prop="group.name" label="出口名称" min-width="160" />
        <el-table-column label="在线服务器" width="115"><template #default="{ row }">{{ row.online }} / {{ row.servers.length }}</template></el-table-column>
        <el-table-column label="出口负载策略" min-width="150"><template #default="{ row }">{{ exitBalanceLabels[row.group.strategy] || exitBalanceLabels.least_connections }}</template></el-table-column>
        <el-table-column prop="group.description" label="备注" min-width="130" show-overflow-tooltip />
        <el-table-column label="状态" width="85"><template #default="{ row }">{{ row.group.enabled ? '启用' : '停用' }}</template></el-table-column>
        <el-table-column label="操作" min-width="190">
          <template #default="{ row }">
            <el-button link type="primary" @click="$emit('createServer', row.group)">对接新服务器</el-button>
            <el-button link type="primary" @click="$emit('manage', row.group)">管理绑定</el-button>
          </template>
        </el-table-column>
      </el-table>
    </div>
  </section>
</template>

<style scoped>
.exit-server-groups { margin-bottom: 16px; }
.exit-server-groups .field-tip { margin: 0 0 12px; }
.bound-servers { padding-inline: 18px; }
</style>
