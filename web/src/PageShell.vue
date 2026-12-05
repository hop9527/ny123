<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { ElMessage } from 'element-plus'
import Icon from './Icon.vue'
import BrandLogo from './BrandLogo.vue'
import CommandPalette, { type PaletteItem } from './CommandPalette.vue'
import { api, type Me } from './api'
import { applyTheme, site } from './site'

const props = defineProps<{ me: Me; active: string; admin?: boolean }>()
const route = useRoute()
const copyrightYear = new Date().getFullYear()
const menuOpen = ref(false)
const dark = ref(localStorage.getItem('nekopass-theme-v3') !== 'light')
const paletteOpen = ref(false)
const menuButton = ref<HTMLButtonElement>()

type NavItem = { path: string; label: string; icon: string; key: string }
type NavGroup = { label: string; items: NavItem[] }

const userGroups: NavGroup[] = [
  { label: '总览', items: [{ path: '/', label: '主页', icon: 'home', key: 'home' }] },
  {
    label: '服务',
    items: [
      { path: '/forward_rules', label: '转发规则', icon: 'switch', key: 'rules' },
      { path: '/shop', label: '商城', icon: 'shop', key: 'shop' },
      { path: '/orders', label: '我的订单', icon: 'orders', key: 'orders' },
      { path: '/tickets', label: '工单', icon: 'inbox', key: 'tickets' },
    ],
  },
  {
    label: '账户',
    items: [
      { path: '/profile', label: '个人中心', icon: 'user', key: 'profile' },
      { path: '/referrals', label: '邀请返利', icon: 'users', key: 'referrals' },
    ],
  },
  { label: '监控', items: [{ path: '/node_status', label: '节点状态', icon: 'activity', key: 'probe' }] },
]

const adminGroups: NavGroup[] = [
  { label: '总览', items: [{ path: '/admin', label: '后台首页', icon: 'home', key: 'admin' }] },
  {
    label: '运营',
    items: [
      { path: '/admin/orders', label: '订单查询', icon: 'orders', key: 'orders' },
      { path: '/admin/tickets', label: '工单管理', icon: 'inbox', key: 'tickets' },
      { path: '/admin/announcements', label: '公告管理', icon: 'edit', key: 'announcements' },
    ],
  },
  {
    label: '用户与计费',
    items: [
      { path: '/admin/users', label: '用户管理', icon: 'users', key: 'users' },
      { path: '/admin/plans', label: '套餐管理', icon: 'layers', key: 'plans' },
      { path: '/admin/payment_gateways', label: '支付方式', icon: 'credit-card', key: 'payment_gateways' },
    ],
  },
  {
    label: '网络',
    items: [
      { path: '/admin/nodes', label: '节点管理', icon: 'server', key: 'nodes' },
      { path: '/admin/node_status', label: '节点状态', icon: 'activity', key: 'node_status' },
    ],
  },
  { label: '系统', items: [{ path: '/admin/settings', label: '系统设置', icon: 'settings', key: 'settings' }] },
]

const groups = computed(() => (props.admin ? adminGroups : userGroups))
const paletteItems = computed<PaletteItem[]>(() =>
  groups.value.flatMap(group =>
    group.items.map(item => ({ to: item.path, label: item.label, icon: item.icon, key: item.key, group: group.label }))
  )
)

function closeMenu() {
  if (!menuOpen.value) return
  menuOpen.value = false
  menuButton.value?.focus()
}
watch(() => route.meta.viewKey, () => { menuOpen.value = false })

function onShortcut(event: KeyboardEvent) {
  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
    event.preventDefault()
    paletteOpen.value = !paletteOpen.value
  }
}
onMounted(() => window.addEventListener('keydown', onShortcut))
onUnmounted(() => window.removeEventListener('keydown', onShortcut))

function toggleTheme() {
  dark.value = !dark.value
  applyTheme(dark.value)
}
async function logout() {
  try {
    await api('logout', 'POST', {})
    location.assign('/login')
  } catch (error) {
    ElMessage.error((error as Error).message)
  }
}
</script>
<template>
  <div class="app-shell" @keydown.esc="closeMenu">
    <a class="skip-link" href="#main-content">跳到主要内容</a>
    <header class="topbar">
      <div class="topbar-brand">
        <button ref="menuButton" class="mobile-menu icon-button" :aria-label="menuOpen ? '关闭菜单' : '打开菜单'"
          :aria-expanded="menuOpen" aria-controls="workspace-menu" @click="menuOpen = !menuOpen">
          <Icon :name="menuOpen ? 'close' : 'menu'" />
        </button>
        <RouterLink :to="admin ? '/admin' : '/'" :aria-label="site.name">
          <BrandLogo />
          <span class="brand-site-name">{{ site.name }}</span>
          <span v-if="admin" class="admin-area-badge">管理后台</span>
        </RouterLink>
      </div>
      <div class="topbar-actions">
        <button class="palette-trigger" type="button" aria-label="快速导航" @click="paletteOpen = true">
          <Icon name="search" />
          <span class="palette-trigger-text">搜索页面</span>
          <kbd>Ctrl K</kbd>
        </button>
        <RouterLink v-if="admin" class="area-link" to="/">用户端</RouterLink>
        <RouterLink v-else-if="me.is_admin" class="area-link" to="/admin">管理后台</RouterLink>
        <el-dropdown trigger="click">
          <button class="account-button" type="button">
            <Icon name="user" />
            <span class="account-name">{{ me.username }}</span>
            <Icon name="chevron-down" />
          </button>
          <template #dropdown>
            <el-dropdown-menu>
              <el-dropdown-item v-if="me.is_admin">
                <RouterLink :to="admin ? '/' : '/admin'" class="dropdown-link"><Icon name="settings" />{{ admin ? '用户端' : '管理后台' }}</RouterLink>
              </el-dropdown-item>
              <el-dropdown-item>
                <RouterLink to="/profile" class="dropdown-link"><Icon name="user" />个人中心</RouterLink>
              </el-dropdown-item>
              <el-dropdown-item divided @click="logout">
                <span class="dropdown-link"><Icon name="log-out" />退出登录</span>
              </el-dropdown-item>
            </el-dropdown-menu>
          </template>
        </el-dropdown>
        <button class="icon-button" type="button" :aria-label="dark ? '切换浅色模式' : '切换深色模式'" @click="toggleTheme">
          <Icon :name="dark ? 'sun' : 'moon'" />
        </button>
      </div>
    </header>

    <button v-if="menuOpen" class="menu-backdrop" aria-label="关闭导航" @click="closeMenu"></button>
    <aside id="workspace-menu" class="sidebar" :class="{ open: menuOpen }">
      <nav aria-label="主导航">
        <div v-for="group in groups" :key="group.label" class="sidebar-group">
          <p class="sidebar-group-label">{{ group.label }}</p>
          <RouterLink v-for="item in group.items" :key="item.path" :to="item.path"
            :class="{ active: active === item.key }" :aria-current="active === item.key ? 'page' : undefined"
            @click="menuOpen = false">
            <Icon :name="item.icon" />
            <span>{{ item.label }}</span>
            <span v-if="admin && item.key === 'tickets'" id="sidebar-ticket-count"></span>
          </RouterLink>
        </div>
      </nav>
    </aside>

    <div class="workspace">
      <main id="main-content" class="workspace-content" tabindex="-1"><slot /></main>
      <footer class="workspace-footer" role="contentinfo" aria-label="系统版权">
        <span>© {{ copyrightYear }} {{ site.name }}</span>
        <span v-if="site.copyrightNumber">系统版权编号 {{ site.copyrightNumber }}</span>
      </footer>
    </div>

    <CommandPalette v-model:open="paletteOpen" :items="paletteItems" :active="active" />
  </div>
</template>
<style scoped>
.palette-trigger {
  display: inline-flex; align-items: center; gap: 7px;
  height: 32px; padding: 0 10px; margin-right: 4px;
  border: 1px solid var(--border); border-radius: var(--radius-sm);
  background: var(--surface); color: var(--muted-foreground); font-size: 12px;
  /* 顶栏空间紧张时按钮不能被压扁把文字挤成两行。 */
  flex: 0 0 auto; white-space: nowrap;
}
.palette-trigger-text { white-space: nowrap; }
.palette-trigger:hover { background: var(--muted); color: var(--foreground); }
.palette-trigger .ui-icon { width: 14px; height: 14px; }
.palette-trigger kbd {
  padding: 1px 5px; border: 1px solid var(--border); border-radius: 4px;
  font-size: 10px; font-family: var(--font-mono); color: var(--muted-foreground);
}
.dropdown-link { display: inline-flex; align-items: center; gap: 8px; font-size: 13px; }
.dropdown-link .ui-icon { width: 15px; height: 15px; color: var(--muted-foreground); }
.account-button .ui-icon { width: 15px; height: 15px; color: var(--muted-foreground); }
@media (max-width: 760px) {
  .palette-trigger-text, .palette-trigger kbd { display: none; }
  .palette-trigger { width: 32px; padding: 0; justify-content: center; }
}
</style>
