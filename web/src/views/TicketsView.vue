<script setup lang="ts">
import { computed, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import PageContent from '../PageContent.vue'
import PageHeader from '../PageHeader.vue'
import CaptchaInput from '../CaptchaInput.vue'
import Icon from '../Icon.vue'
import { api } from '../api'
import { replacePageURL, usePage } from '../page'
import { dateText } from '../commerce'

type Ticket = { id: number; title: string; username: string; priority: string; status: string; updated_at: string }
type Thread = { id: number; title: string; priority: string; status: string; messages: { id: number; content: string; sender_is_staff: boolean; created_at: string }[]; total: number }

const staff = location.pathname === '/admin/tickets'
const prefix = staff ? 'admin/tickets' : 'tickets'
const states: Record<string, string> = { waiting_staff: '等待客服', waiting_user: '等待用户', closed: '已关闭' }
const priorities: Record<string, string> = { low: '低', medium: '中', high: '高' }

const rows = ref<Ticket[]>([]), page = ref(1), total = ref(0)
const captchaMode = ref('off'), creating = ref(false)
const threadOpen = ref(false), detail = ref<Thread | null>(null), messagePage = ref(1)
const reply = ref(''), loadingThread = ref(false)
const form = ref({ title: '', content: '', priority: 'medium' })
const captcha = ref({ id: '', answer: '' })
const captchaInput = ref<{ refresh(): Promise<void> }>()

const requestedStatus = new URLSearchParams(location.search).get('status') || ''
const statusFilter = ref(Object.hasOwn(states, requestedStatus) ? requestedStatus : '')
const requestedPriority = new URLSearchParams(location.search).get('priority') || ''
const priorityFilter = ref(Object.hasOwn(priorities, requestedPriority) ? requestedPriority : '')
const threadClosed = computed(() => detail.value?.status === 'closed')

const { loading, error, busy, run, refresh } = usePage(async () => {
  const data = await api<{ items: Ticket[]; total: number }>(
    prefix + '?page=' + page.value + '&status=' + encodeURIComponent(statusFilter.value) + '&priority=' + encodeURIComponent(priorityFilter.value)
  )
  rows.value = data.items
  total.value = data.total
  if (!staff) captchaMode.value = (await api<{ captcha_mode: string }>('tickets/config')).captcha_mode
  if (threadOpen.value && detail.value) await loadThread(detail.value.id)
}, { interval: 10000 })

async function filterStatus() {
  page.value = 1
  const url = new URL(location.href)
  for (const [key, value] of [['status', statusFilter.value], ['priority', priorityFilter.value]]) {
    if (value) url.searchParams.set(key, value)
    else url.searchParams.delete(key)
  }
  replacePageURL(url.pathname + url.search)
  await refresh()
}
function create() {
  form.value = { title: '', content: '', priority: 'medium' }
  captcha.value = { id: '', answer: '' }
  creating.value = true
}
async function submit() {
  await run(async () => {
    try {
      const data = await api<{ id: number }>('tickets', 'POST', { ...form.value, captcha_id: captcha.value.id, captcha: captcha.value.answer })
      creating.value = false
      page.value = 1
      await refresh()
      await openThread(data.id)
      ElMessage.success('工单已提交')
    } catch (e) {
      await captchaInput.value?.refresh()
      throw e
    }
  })
}
function openRow(row: Ticket) {
  void openThread(row.id)
}
async function loadThread(id: number) {
  detail.value = await api<Thread>(`${prefix}/${id}?page=${messagePage.value}`)
}
async function openThread(id: number) {
  loadingThread.value = true
  try {
    messagePage.value = 1
    reply.value = ''
    await loadThread(id)
    if (detail.value!.total > 100) {
      messagePage.value = Math.ceil(detail.value!.total / 100)
      await loadThread(id)
    }
    threadOpen.value = true
  } catch (e) {
    ElMessage.error((e as Error).message)
  } finally {
    loadingThread.value = false
  }
}
async function send() {
  if (!detail.value) return
  await run(async () => {
    await api(`${prefix}/${detail.value!.id}/messages`, 'POST', { content: reply.value })
    reply.value = ''
    messagePage.value = Math.ceil((detail.value!.total + 1) / 100)
    await loadThread(detail.value!.id)
    await refresh()
  })
}
async function changeStatus() {
  if (!detail.value) return
  const close = !threadClosed.value
  try {
    if (close) await ElMessageBox.confirm('关闭此工单？后续可重新打开。', '关闭工单', { confirmButtonText: '关闭', cancelButtonText: '取消' })
    await run(async () => {
      await api(`${prefix}/${detail.value!.id}/status`, 'PUT', { status: close ? 'closed' : 'open' })
      await loadThread(detail.value!.id)
      await refresh()
    })
  } catch { /* cancelled */ }
}
</script>
<template>
  <PageContent :loading="loading" :error="error">
    <PageHeader :title="staff ? '工单管理' : '我的工单'" :description="staff ? '处理用户提交的问题' : '提交问题并跟踪处理进度'">
      <template #actions>
        <el-button v-if="!staff" type="primary" @click="create"><Icon name="plus" />发起工单</el-button>
        <el-button v-else @click="refresh"><Icon name="refresh" />刷新</el-button>
      </template>
    </PageHeader>

    <section class="surface">
      <div class="data-toolbar">
        <template v-if="staff">
          <el-select v-model="statusFilter" placeholder="全部状态" aria-label="工单状态筛选" @change="filterStatus" style="width: 132px">
            <el-option label="全部状态" value="" />
            <el-option v-for="(label, value) in states" :key="value" :label="label" :value="value" />
          </el-select>
          <el-select v-model="priorityFilter" placeholder="全部优先级" aria-label="工单优先级筛选" @change="filterStatus" style="width: 132px">
            <el-option label="全部优先级" value="" />
            <el-option v-for="(label, value) in priorities" :key="value" :label="label" :value="value" />
          </el-select>
        </template>
        <span class="toolbar-count">共 {{ total }} 条</span>
      </div>

      <el-table :data="rows" empty-text="暂无工单" @row-click="openRow">
        <el-table-column label="标题" min-width="260">
          <template #default="{ row }">
            <button type="button" class="ticket-subject" :title="row.title" :disabled="loadingThread" @click.stop="openThread(row.id)">
              <span class="ticket-id">#{{ row.id }}</span>{{ row.title }}
            </button>
          </template>
        </el-table-column>
        <el-table-column v-if="staff" prop="username" label="用户" min-width="160" show-overflow-tooltip />
        <el-table-column label="优先级" width="90">
          <template #default="{ row }">
            <span class="priority-label" :class="row.priority">
              {{ priorities[row.priority] }}
            </span>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="110">
          <template #default="{ row }">
            <span class="status-badge" :class="row.status === 'closed' ? 'muted' : row.status === 'waiting_staff' ? 'warning' : 'healthy'">
              {{ states[row.status] }}
            </span>
          </template>
        </el-table-column>
        <el-table-column label="最近更新" min-width="170">
          <template #default="{ row }">{{ dateText(row.updated_at) }}</template>
        </el-table-column>
      </el-table>

      <div class="ticket-pagination">
        <el-pagination v-model:current-page="page" :page-size="20" :total="total" layout="prev, pager, next, total" @current-change="refresh" />
      </div>
    </section>

    <el-dialog v-model="creating" title="发起工单" width="620px" class="managed-form-dialog" destroy-on-close>
      <el-form label-position="top" @submit.prevent="submit">
        <el-form-item label="标题"><el-input v-model="form.title" maxlength="128" /></el-form-item>
        <el-form-item label="优先级">
          <el-select v-model="form.priority">
            <el-option label="低" value="low" />
            <el-option label="中" value="medium" />
            <el-option label="高" value="high" />
          </el-select>
        </el-form-item>
        <el-form-item label="问题描述">
          <el-input v-model="form.content" type="textarea" :rows="7" maxlength="5000" show-word-limit placeholder="请描述遇到的问题" />
        </el-form-item>
        <CaptchaInput ref="captchaInput" v-model="captcha" endpoint="tickets/captcha" :mode="captchaMode" />
      </el-form>
      <template #footer>
        <el-button @click="creating = false">取消</el-button>
        <el-button type="primary" :loading="busy" @click="submit">提交工单</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="threadOpen" :title="detail?.title || '工单'" width="760px" class="managed-form-dialog">
      <template v-if="detail">
        <div class="thread-heading">
          <span class="priority-label" :class="detail.priority">
            {{ priorities[detail.priority] }}优先级
          </span>
          <span class="status-badge" :class="threadClosed ? 'muted' : 'healthy'">{{ states[detail.status] }}</span>
          <span class="thread-id">#{{ detail.id }}</span>
          <el-button size="small" :loading="busy" @click="changeStatus">{{ threadClosed ? '重新打开' : '关闭工单' }}</el-button>
        </div>

        <div class="ticket-thread">
          <article v-for="message in detail.messages" :key="message.id" :class="['ticket-message', { staff: message.sender_is_staff }]">
            <div class="message-meta">
              <strong>{{ message.sender_is_staff ? '客服' : '用户' }}</strong>
              <time>{{ dateText(message.created_at) }}</time>
            </div>
            <p>{{ message.content }}</p>
          </article>
        </div>

        <el-pagination v-if="detail.total > 100" v-model:current-page="messagePage" :page-size="100" :total="detail.total"
          layout="prev, pager, next" class="thread-pagination" @current-change="loadThread(detail.id)" />

        <el-input v-if="!threadClosed" v-model="reply" type="textarea" :rows="4" maxlength="5000" show-word-limit placeholder="输入回复内容" />
        <p v-else class="field-tip">工单已关闭，需要继续沟通时可重新打开。</p>
      </template>
      <template #footer>
        <el-button @click="threadOpen = false">返回列表</el-button>
        <el-button v-if="!threadClosed" type="primary" :loading="busy" :disabled="!reply.trim()" @click="send">发送回复</el-button>
      </template>
    </el-dialog>
  </PageContent>
</template>
<style scoped>
.ticket-subject {
  display: inline-flex; align-items: baseline; gap: 6px; max-width: 100%;
  border: 0; background: transparent; padding: 0; text-align: left;
  font-size: 13px; color: var(--foreground);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.ticket-subject:hover { text-decoration: underline; text-underline-offset: 3px; }
.ticket-subject:disabled { color: var(--muted-foreground); }
.ticket-id { font-family: var(--font-mono); font-size: 11px; color: var(--muted-foreground); }
.ticket-pagination { display: flex; justify-content: flex-end; padding: 14px 16px; border-top: 1px solid var(--border); }
.thread-heading { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-bottom: 16px; }
.thread-heading .el-button { margin-left: auto; }
.thread-id { font-family: var(--font-mono); font-size: 11px; color: var(--muted-foreground); }
.ticket-thread { display: flex; flex-direction: column; gap: 10px; max-height: 46vh; overflow: auto; margin-bottom: 16px; padding-right: 2px; }
.ticket-message { padding: 12px 14px; border: 1px solid var(--border); border-radius: var(--radius); background: var(--muted); }
.ticket-message.staff { background: var(--surface); border-color: var(--border-strong); }
.message-meta { display: flex; justify-content: space-between; gap: 14px; margin-bottom: 6px; font-size: 11px; color: var(--muted-foreground); }
.message-meta strong { font-size: 12px; color: var(--foreground); }
.ticket-message p { margin: 0; white-space: pre-wrap; overflow-wrap: anywhere; line-height: 1.75; }
.thread-pagination { margin-bottom: 14px; justify-content: center; }
@media (max-width: 700px) {
  .ticket-pagination { justify-content: flex-start; }
}
</style>
