<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import PageContent from '../PageContent.vue'
import PageHeader from '../PageHeader.vue'
import Icon from '../Icon.vue'
import { usePage } from '../page'
import { api } from '../api'

type Notice = { id: number; title: string; content: string; truncated: boolean }
const items = ref<Notice[]>([]), page = ref(1), total = ref(0), index = ref(0)
const switching = ref(false), detail = ref<Notice | null>(null), dialog = ref(false), reading = ref(false)
const paused = ref(false), hovering = ref(false)

const current = computed(() => items.value[index.value])
const preview = computed(() => {
  const n = current.value
  if (!n) return ''
  return n.content.slice(0, 220) + (n.truncated || n.content.length > 220 ? ' …' : '')
})
const position = computed(() => (page.value - 1) * 20 + index.value + 1)

const { loading, error, refresh } = usePage(async () => {
  const selected = current.value?.id
  let data = await api<{ items: Notice[]; total: number }>('announcements?page=' + page.value)
  if (page.value > 1 && (page.value - 1) * 20 >= data.total) {
    page.value = 1
    data = await api('announcements?page=1')
  }
  items.value = data.items
  total.value = data.total
  const found = items.value.findIndex(n => n.id === selected)
  index.value = found >= 0 ? found : Math.min(index.value, Math.max(0, items.value.length - 1))
}, { interval: 30000 })

let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  timer = setInterval(() => {
    if (document.hidden || dialog.value || paused.value || hovering.value || total.value < 2) return
    void move(1)
  }, 8000)
})
onUnmounted(() => { if (timer) clearInterval(timer) })

async function move(direction: number) {
  if (switching.value || total.value < 2) return
  const next = index.value + direction
  if (next >= 0 && next < items.value.length) {
    index.value = next
    return
  }
  switching.value = true
  try {
    const pages = Math.max(1, Math.ceil(total.value / 20))
    page.value = ((page.value - 1 + direction + pages) % pages) + 1
    await refresh()
    index.value = direction > 0 ? 0 : Math.max(0, items.value.length - 1)
  } finally {
    switching.value = false
  }
}
async function read() {
  if (!current.value || reading.value) return
  reading.value = true
  try {
    detail.value = await api<Notice>('announcements/' + current.value.id)
    dialog.value = true
  } catch (e) {
    ElMessage.error((e as Error).message)
  } finally {
    reading.value = false
  }
}
function onKeydown(event: KeyboardEvent) {
  if (total.value < 2) return
  if (event.key === 'ArrowLeft') { event.preventDefault(); void move(-1) }
  if (event.key === 'ArrowRight') { event.preventDefault(); void move(1) }
}

const quickLinks = [
  { to: '/forward_rules', label: '转发规则', icon: 'switch' },
  { to: '/shop', label: '商城', icon: 'shop' },
  { to: '/tickets', label: '提交工单', icon: 'inbox' },
]
</script>

<template>
  <PageContent :loading="loading" :error="error">
    <PageHeader title="主页" description="站点公告与常用入口" />

    <div class="home-grid">
      <section class="surface announcement-panel" tabindex="0"
        @mouseenter="hovering = true" @mouseleave="hovering = false"
        @focusin="hovering = true" @focusout="hovering = false" @keydown="onKeydown">
        <div class="section-header">
          <strong>站点公告</strong>
          <div v-if="total > 1" class="notice-controls">
            <button class="icon-button" type="button" aria-label="上一条公告" :disabled="switching" @click="move(-1)">
              <Icon name="arrow-left" />
            </button>
            <span class="notice-position">{{ position }} / {{ total }}</span>
            <button class="icon-button" type="button" aria-label="下一条公告" :disabled="switching" @click="move(1)">
              <Icon name="chevron-right" />
            </button>
            <button class="notice-pause" type="button" :aria-pressed="paused"
              :aria-label="paused ? '继续自动轮播' : '暂停自动轮播'" @click="paused = !paused">
              <Icon :name="paused ? 'play' : 'pause'" />
            </button>
          </div>
        </div>
        <div v-if="current" class="notice-preview">
          <Transition name="notice" mode="out-in">
            <div :key="current.id">
              <h2>{{ current.title }}</h2>
              <p>{{ preview }}</p>
              <el-button link type="primary" :loading="reading" @click="read">
                查看全文
                <Icon name="chevron-right" />
              </el-button>
            </div>
          </Transition>
        </div>
        <div v-else class="empty-state">
          <div class="empty-icon"><Icon name="inbox" /></div>
          <strong>暂无公告</strong>
          <p>站点发布新公告后会显示在这里。</p>
        </div>
      </section>

      <aside class="home-side">
        <nav class="surface home-links" aria-label="常用入口">
          <RouterLink v-for="link in quickLinks" :key="link.to" :to="link.to" class="home-link">
            <Icon :name="link.icon" />
            <span>{{ link.label }}</span>
            <Icon name="chevron-right" class="home-link-chevron" />
          </RouterLink>
        </nav>
      </aside>
    </div>

    <el-dialog v-model="dialog" :title="detail?.title || '站点公告'" width="720px" class="managed-form-dialog">
      <p class="notice-full">{{ detail?.content }}</p>
    </el-dialog>
  </PageContent>
</template>
<style scoped>
.home-grid {
  display: grid; grid-template-columns: minmax(0, 1.8fr) minmax(0, 1fr); gap: 16px; align-items: start;
}
.notice-controls { display: flex; align-items: center; gap: 4px; }
.notice-controls .icon-button { width: 28px; height: 28px; }
.notice-controls .icon-button:disabled { opacity: .4; cursor: default; }
.notice-position { min-width: 56px; text-align: center; font-size: 12px; color: var(--muted-foreground); font-variant-numeric: tabular-nums; }
.notice-pause {
  display: inline-flex; align-items: center; justify-content: center;
  width: 28px; height: 28px; margin-left: 4px;
  border: 1px solid var(--border); border-radius: var(--radius-sm);
  background: var(--surface); color: var(--muted-foreground);
}
.notice-pause:hover { background: var(--muted); color: var(--foreground); }
.notice-pause .ui-icon { width: 13px; height: 13px; }
.notice-preview { padding: 22px; min-height: 200px; }
.notice-preview h2 { font-size: 17px; font-weight: 600; margin: 0 0 12px; }
.notice-preview p {
  white-space: pre-line; line-height: 1.85; overflow-wrap: anywhere;
  max-height: 150px; overflow: hidden; color: var(--el-text-color-regular); margin: 0 0 14px;
}
.notice-preview :deep(.ui-icon) { margin-left: 4px; width: 13px; height: 13px; }
.notice-full { white-space: pre-wrap; overflow-wrap: anywhere; line-height: 1.85; max-height: 62vh; overflow: auto; font-size: 13px; margin: 0; }
.notice-enter-active, .notice-leave-active { transition: opacity .16s ease; }
.notice-enter-from, .notice-leave-to { opacity: 0; }
.home-links { display: flex; flex-direction: column; padding: 6px; }
.home-link {
  display: flex; align-items: center; gap: 10px; padding: 11px 12px;
  border-radius: var(--radius-sm); font-size: 13px;
}
.home-link:hover { background: var(--muted); }
.home-link > .ui-icon:first-child { color: var(--muted-foreground); }
.home-link-chevron { margin-left: auto; color: var(--muted-foreground); width: 14px; height: 14px; }
@media (max-width: 900px) {
  .home-grid { grid-template-columns: 1fr; }
}
</style>
