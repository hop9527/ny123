<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import PageContent from '../PageContent.vue'
import PageHeader from '../PageHeader.vue'
import Icon from '../Icon.vue'
import { usePage, consumeCreateIntent } from '../page'
import { api } from '../api'

type Notice = { id: number; title: string; content: string; published: boolean; sort_order: number }

const notices = ref<Notice[]>([]), page = ref(1), total = ref(0)
const dialog = ref(false), id = ref(0)
const form = reactive({ title: '', content: '', published: true, sort_order: 0 })
let createWhenReady = false
onMounted(() => { createWhenReady = consumeCreateIntent() })

const { loading, error, busy, run, refresh } = usePage(async () => {
  const data = await api<{ items: Notice[]; total: number }>('admin/announcements?page=' + page.value)
  notices.value = data.items
  total.value = data.total
  if (createWhenReady) { createWhenReady = false; edit() }
})

function edit(n?: Notice) {
  id.value = n?.id || 0
  Object.assign(form, n
    ? { title: n.title, content: n.content, published: n.published, sort_order: n.sort_order }
    : { title: '', content: '', published: true, sort_order: 0 })
  dialog.value = true
}
async function save() {
  await run(async () => {
    await api('admin/announcements' + (id.value ? '/' + id.value : ''), id.value ? 'PUT' : 'POST', form)
    dialog.value = false
    await refresh()
    ElMessage.success('公告已保存')
  })
}
async function remove(n: Notice) {
  try {
    await ElMessageBox.confirm('删除公告「' + n.title + '」？', '删除公告', { confirmButtonText: '删除', cancelButtonText: '取消' })
    await run(async () => {
      await api('admin/announcements/' + n.id, 'DELETE', {})
      await refresh()
    })
  } catch { /* cancelled */ }
}
</script>

<template>
  <PageContent :loading="loading" :error="error">
    <PageHeader title="公告管理" description="发布与维护站点公告">
      <template #actions>
        <a class="area-link" href="/" target="_blank" rel="noopener">查看主页</a>
        <el-button type="primary" @click="edit()"><Icon name="plus" />添加公告</el-button>
      </template>
    </PageHeader>

    <section class="surface">
      <div class="data-toolbar">
        <span class="toolbar-count">共 {{ total }} 条公告</span>
        <span class="toolbar-spacer" />
        <el-button @click="refresh"><Icon name="refresh" />刷新</el-button>
      </div>

      <el-table :data="notices" empty-text="暂无公告">
        <el-table-column prop="title" label="标题" min-width="220" show-overflow-tooltip />
        <el-table-column label="状态" width="100">
          <template #default="{ row }">
            <span class="status-badge" :class="row.published ? 'healthy' : 'muted'">{{ row.published ? '已发布' : '草稿' }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="sort_order" label="排序" width="90" />
        <el-table-column label="操作" fixed="right" width="120" align="center">
          <template #default="{ row }">
            <div class="table-action-buttons">
              <el-button link type="primary" @click="edit(row)">编辑</el-button>
              <el-button link type="danger" @click="remove(row)">删除</el-button>
            </div>
          </template>
        </el-table-column>
      </el-table>

      <div class="table-pagination">
        <el-pagination v-model:current-page="page" :page-size="20" :total="total" layout="prev, pager, next, total" @current-change="refresh" />
      </div>
    </section>

    <el-dialog v-model="dialog" :title="id ? '编辑公告' : '添加公告'" width="700px" class="managed-form-dialog">
      <el-form label-position="top">
        <el-form-item label="标题"><el-input v-model="form.title" maxlength="128" /></el-form-item>
        <el-form-item label="正文">
          <el-input v-model="form.content" type="textarea" :rows="12" placeholder="纯文本，支持换行" />
        </el-form-item>
        <el-form-item label="排序">
          <el-input-number v-model="form.sort_order" :min="-1000000" :max="1000000" />
          <span class="field-tip">数值越小越靠前</span>
        </el-form-item>
        <el-form-item label="发布公告"><el-switch v-model="form.published" /></el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialog = false">取消</el-button>
        <el-button type="primary" :loading="busy" @click="save">保存公告</el-button>
      </template>
    </el-dialog>
  </PageContent>
</template>

<style scoped>
.table-pagination { display: flex; justify-content: flex-end; padding: 14px 16px; border-top: 1px solid var(--border); }
</style>
