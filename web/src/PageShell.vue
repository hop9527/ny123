<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { ElMessage } from 'element-plus'
import Icon from './Icon.vue'
import BrandLogo from './BrandLogo.vue'
import { api, type Me } from './api'
import { applyTheme, site } from './site'
const props = defineProps<{ me: Me; active: string; admin?: boolean }>()
const route = useRoute()
const copyrightYear = new Date().getFullYear()
const menuOpen = ref(false), dark = ref(localStorage.getItem('nekopass-theme-v3') !== 'light')
const menuButton = ref<HTMLButtonElement>()
function closeMenu() {
  if (!menuOpen.value) return
  menuOpen.value = false
  menuButton.value?.focus()
}
watch(() => route.meta.viewKey, () => { menuOpen.value = false })
const userLinks = [{path:'/',label:'主页',icon:'home',key:'home'},{path:'/profile',label:'个人中心',icon:'user',key:'profile'},{path:'/forward_rules',label:'转发规则',icon:'rules',key:'rules'},{path:'/shop',label:'商城',icon:'shop',key:'shop'},{path:'/orders',label:'我的订单',icon:'orders',key:'orders'},{path:'/tickets',label:'工单',icon:'rules',key:'tickets'},{path:'/referrals',label:'邀请返利',icon:'user',key:'referrals'},{path:'/node_status',label:'节点状态',icon:'node',key:'probe'}]
const adminLinks = [{path:'/admin',label:'后台首页',icon:'home',key:'admin'},{path:'/admin/orders',label:'订单查询',icon:'orders',key:'orders'},{path:'/admin/tickets',label:'工单管理',icon:'rules',key:'tickets'},{path:'/admin/announcements',label:'公告管理',icon:'edit',key:'announcements'},{path:'/admin/users',label:'用户管理',icon:'user',key:'users'},{path:'/admin/plans',label:'套餐管理',icon:'folder',key:'plans'},{path:'/admin/nodes',label:'节点管理',icon:'node',key:'nodes'},{path:'/admin/node_status',label:'节点状态',icon:'stats',key:'node_status'},{path:'/admin/payment_gateways',label:'支付方式',icon:'wallet',key:'payment_gateways'},{path:'/admin/settings',label:'系统设置',icon:'settings',key:'settings'}]
const links = computed(() => props.admin ? adminLinks : userLinks)
async function logout() { try { await api('logout','POST',{}); location.assign('/login') } catch(e) { ElMessage.error((e as Error).message) } }
</script>
<template>
 <div class="app-shell" @keydown.esc="closeMenu">
  <header class="topbar">
   <div class="topbar-brand"><button ref="menuButton" class="mobile-menu icon-button" :aria-label="menuOpen ? '关闭菜单' : '打开菜单'" :aria-expanded="menuOpen" aria-controls="workspace-menu" @click="menuOpen=!menuOpen"><Icon name="menu" /></button><RouterLink :to="admin ? '/admin' : '/'" :aria-label="site.name"><BrandLogo /><span class="brand-site-name">{{site.name}}</span><span v-if="admin" class="admin-area-badge">管理后台</span></RouterLink></div>
   <div class="topbar-actions">
    <RouterLink v-if="admin" class="area-link" to="/">返回用户端</RouterLink><RouterLink v-else-if="me.is_admin" class="area-link" to="/admin">管理后台</RouterLink>
    <el-dropdown trigger="click"><el-button class="account-button"><span class="account-name">{{ me.username }}</span><span class="account-divider"></span><Icon name="user" /></el-button><template #dropdown><el-dropdown-menu><el-dropdown-item><RouterLink to="/profile">个人中心</RouterLink></el-dropdown-item><el-dropdown-item divided @click="logout">退出登录</el-dropdown-item></el-dropdown-menu></template></el-dropdown>
    <button class="icon-button" :aria-label="dark ? '切换浅色模式' : '切换深色模式'" @click="dark=!dark;applyTheme(dark)"><Icon :name="dark ? 'sun' : 'moon'" /></button>
   </div>
  </header>
  <button v-if="menuOpen" class="menu-backdrop" aria-label="关闭导航" @click="closeMenu"></button>
  <aside id="workspace-menu" class="sidebar" :class="{open:menuOpen}"><nav>
   <RouterLink v-for="item in links" :key="item.path" :to="item.path" :class="{active:active===item.key}" :aria-current="active===item.key ? 'page' : undefined" @click="menuOpen=false">
    <Icon :name="item.icon" />{{ item.label }}<span v-if="admin && item.key==='tickets'" id="sidebar-ticket-count"></span>
   </RouterLink>
  </nav></aside>
  <div class="workspace">
   <main class="workspace-content"><slot /></main>
   <footer class="workspace-footer" aria-label="系统版权">
    <span>© {{ copyrightYear }} {{ site.name }}</span>
    <span v-if="site.copyrightNumber">系统版权编号 {{ site.copyrightNumber }}</span>
   </footer>
  </div>
 </div>
</template>
<style scoped>
#sidebar-ticket-count { display: contents }
</style>
