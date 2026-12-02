<script setup lang="ts">
import { ref } from 'vue'
import { useRoute } from 'vue-router'
import { ElMessage } from 'element-plus'
import PageContent from '../PageContent.vue'
import { api } from '../api'
import { usePage } from '../page'

type Binding = {node_name: string; server_name: string; url: string}
const route = useRoute()
const endpoint = `admin/nodes/${route.params.id}/servers/${route.params.serverID}/terminal`
const data = ref<Binding>()
const address = ref('')
const { loading, error, busy, run } = usePage(async () => {
  data.value = await api<Binding>(endpoint)
  address.value = data.value.url
  if (address.value && route.query.settings !== '1') window.location.replace(address.value)
})
function save() {
  return run(async () => {
    data.value = await api<Binding>(endpoint,'PUT',{url:address.value.trim()})
    address.value = data.value.url
    ElMessage.success(address.value ? '终端地址已保存' : '终端地址已移除')
  })
}
</script>
<template>
  <PageContent :loading="loading" :error="error">
    <section v-if="data" class="surface">
      <div class="section-header"><strong>{{ data.node_name }} / {{ data.server_name }} · 服务器终端</strong><RouterLink to="/admin/node_status">返回节点状态</RouterLink></div>
      <div class="section-body settings-form">
        <el-form label-position="top" @submit.prevent="save">
          <el-form-item label="这台服务器的网页终端地址">
            <el-input v-model="address" placeholder="https://console.example.com/terminal" clearable />
            <span class="field-tip">填写已授权的宝塔、云控制台或其他网页终端的固定地址。打开后沿用该终端的登录状态。请勿填写密码或临时登录票据。</span>
          </el-form-item>
          <el-button type="primary" native-type="submit" :loading="busy">保存地址</el-button>
          <a v-if="data.url" class="back-link" :href="data.url" rel="noreferrer">打开已绑定终端</a>
        </el-form>
      </div>
    </section>
  </PageContent>
</template>
