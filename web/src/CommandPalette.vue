<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import Icon from './Icon.vue'

export type PaletteItem = { label: string; to: string; icon: string; group: string; key?: string }
const props = defineProps<{ open: boolean; items: PaletteItem[]; active?: string }>()
const emit = defineEmits<{ (event: 'update:open', value: boolean): void }>()
const router = useRouter()
const query = ref('')
const cursor = ref(0)
const input = ref<HTMLInputElement>()

const matches = computed(() => {
  const needle = query.value.trim().toLowerCase()
  if (!needle) return props.items
  return props.items.filter(item => item.label.toLowerCase().includes(needle) || item.group.toLowerCase().includes(needle))
})
const grouped = computed(() => {
  const groups = new Map<string, PaletteItem[]>()
  for (const item of matches.value) {
    const list = groups.get(item.group) ?? []
    list.push(item)
    groups.set(item.group, list)
  }
  return [...groups.entries()]
})

watch(() => props.open, async open => {
  if (!open) return
  query.value = ''
  cursor.value = 0
  await nextTick()
  input.value?.focus()
})
watch(query, () => { cursor.value = 0 })

function close() { emit('update:open', false) }
function go(item: PaletteItem) {
  close()
  if (item.to !== router.currentRoute.value.path) void router.push(item.to)
}
function onKeydown(event: KeyboardEvent) {
  const total = matches.value.length
  if (event.key === 'Escape') { event.preventDefault(); close(); return }
  if (!total) return
  if (event.key === 'ArrowDown') { event.preventDefault(); cursor.value = (cursor.value + 1) % total }
  else if (event.key === 'ArrowUp') { event.preventDefault(); cursor.value = (cursor.value - 1 + total) % total }
  else if (event.key === 'Enter') { event.preventDefault(); go(matches.value[cursor.value]) }
}
</script>

<template>
  <Teleport to="body">
    <Transition name="palette">
      <div v-if="open" class="palette-overlay" @click.self="close">
        <div class="palette" role="dialog" aria-modal="true" aria-label="快速导航" @keydown="onKeydown">
          <div class="palette-search">
            <Icon name="search" />
            <input ref="input" v-model="query" type="text" placeholder="搜索页面…" aria-label="搜索页面"
              autocomplete="off" spellcheck="false">
            <kbd>Esc</kbd>
          </div>
          <div class="palette-results" role="listbox">
            <template v-for="[group, list] in grouped" :key="group">
              <p class="palette-group">{{ group }}</p>
              <button v-for="item in list" :key="item.to" type="button" role="option"
                :aria-selected="matches[cursor]?.to === item.to" :class="{ active: matches[cursor]?.to === item.to }"
                @click="go(item)" @mousemove="cursor = matches.indexOf(item)">
                <Icon :name="item.icon" />
                <span>{{ item.label }}</span>
                <span v-if="active === item.key" class="palette-current">当前</span>
              </button>
            </template>
            <p v-if="!matches.length" class="palette-empty">没有匹配的页面</p>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.palette-overlay {
  position: fixed; inset: 0; z-index: 80;
  display: flex; justify-content: center; align-items: flex-start;
  padding: 12vh 16px 16px;
  background: rgb(0 0 0 / 0.4);
  backdrop-filter: blur(3px);
}
.palette {
  width: min(100%, 520px); overflow: hidden;
  border: 1px solid var(--border); border-radius: var(--radius-lg);
  background: var(--surface);
  box-shadow: 0 30px 80px rgb(0 0 0 / 0.28);
}
.palette-search {
  display: flex; align-items: center; gap: 10px;
  padding: 12px 14px; border-bottom: 1px solid var(--border);
  color: var(--muted-foreground);
}
.palette-search input {
  flex: 1; min-width: 0; border: 0; background: transparent; outline: none;
  color: var(--foreground); font-size: 14px;
}
.palette-search kbd {
  padding: 1px 6px; border: 1px solid var(--border); border-radius: 5px;
  background: var(--muted); color: var(--muted-foreground); font-size: 10px; font-family: var(--font-mono);
}
.palette-results { max-height: 52vh; overflow-y: auto; padding: 6px; }
.palette-group {
  margin: 8px 0 4px; padding: 0 8px;
  font-size: 11px; font-weight: 500; color: var(--muted-foreground);
}
.palette-results button {
  display: flex; align-items: center; gap: 10px; width: 100%;
  padding: 8px 10px; border: 0; border-radius: var(--radius-sm);
  background: transparent; color: var(--foreground); font-size: 13px; text-align: left;
}
.palette-results button.active { background: var(--muted); }
.palette-results button .ui-icon { width: 15px; height: 15px; color: var(--muted-foreground); }
.palette-current { margin-left: auto; font-size: 10px; color: var(--muted-foreground); }
.palette-empty { margin: 0; padding: 24px; text-align: center; font-size: 12px; color: var(--muted-foreground); }
.palette-enter-active, .palette-leave-active { transition: opacity .14s ease; }
.palette-enter-from, .palette-leave-to { opacity: 0; }
</style>
