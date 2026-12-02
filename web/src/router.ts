import { createRouter, createWebHistory, type RouteLocationNormalized, type RouteRecordRaw } from 'vue-router'
import { ref, type Component } from 'vue'
import { api, APIError, type Me } from './api'

declare module 'vue-router' {
  interface RouteMeta {
    title?: string
    menu?: string
    admin?: boolean
    me?: Me
    error?: string
    viewKey?: number
    // Fills the window without the navigation shell (the server terminal).
    bare?: boolean
  }
}

type LoadView = () => Promise<{ default: Component }>
function page(path: string, title: string, menu: string, component: LoadView, props?: Record<string, unknown>): RouteRecordRaw {
  return { path, component, props, meta: { title, menu, admin: path.startsWith('/admin') } }
}
function bare(route: RouteRecordRaw): RouteRecordRaw {
  return { ...route, meta: { ...route.meta, bare: true } } as RouteRecordRaw
}

const tickets = () => import('./views/TicketsView.vue')
const nodes = () => import('./views/AdminNodesView.vue')
const routes: RouteRecordRaw[] = [
  page('/login', '登录', '', () => import('./views/LoginView.vue')),
  page('/register', '注册', '', () => import('./views/RegisterView.vue')),
  page('/', '主页', 'home', () => import('./views/HomeView.vue')),
  page('/profile', '个人中心', 'profile', () => import('./views/ProfileView.vue')),
  page('/forward_rules', '转发规则', 'rules', () => import('./views/ForwardRulesView.vue')),
  page('/shop', '商城', 'shop', () => import('./views/ShopView.vue')),
  page('/orders', '我的订单', 'orders', () => import('./views/OrdersView.vue')),
  page('/tickets', '我的工单', 'tickets', tickets),
  page('/referrals', '邀请返利', 'referrals', () => import('./views/ReferralsView.vue')),
  page('/node_status', '节点状态', 'probe', () => import('./views/NodeStatusView.vue')),
  page('/admin', '管理后台', 'admin', () => import('./views/AdminView.vue')),
  page('/admin/orders', '订单查询', 'orders', () => import('./views/AdminOrdersView.vue')),
  page('/admin/tickets', '工单管理', 'tickets', tickets),
  page('/admin/payment_gateways', '付款网关', 'payment_gateways', () => import('./views/AdminPaymentGatewaysView.vue')),
  page('/admin/announcements', '公告管理', 'announcements', () => import('./views/AdminAnnouncementsView.vue')),
  page('/admin/users', '用户管理', 'users', () => import('./views/AdminUsersView.vue')),
  page('/admin/users/:id([1-9]\\d*)/forward_rules', '用户转发规则管理', 'users', () => import('./views/AdminUserRulesView.vue')),
  page('/admin/plans', '套餐管理', 'plans', () => import('./views/AdminPlansView.vue')),
  page('/admin/nodes', '节点管理', 'nodes', nodes, { view: 'nodes' }),
  page('/admin/node_status', '节点状态', 'node_status', () => import('./views/AdminNodeStatusView.vue')),
  page('/admin/node_groups', '节点组管理', 'nodes', nodes, { view: 'groups' }),
  page('/admin/nodes/:id([1-9]\\d*)/ddns', '节点 DDNS', 'nodes', () => import('./views/AdminNodeDDNSView.vue')),
  page('/admin/nodes/:id([1-9]\\d*)/ip-recovery', '节点自动换 IP', 'nodes', () => import('./views/AdminNodeIPRecoveryView.vue')),
  page('/admin/nodes/:id([1-9]\\d*)/protocols', '节点传输协议', 'nodes', () => import('./views/AdminNodeProtocolsView.vue')),
  page('/admin/settings', '系统设置', 'settings', () => import('./views/AdminSettingsView.vue')),
  bare(page('/admin/nodes/:id([1-9]\\d*)/servers/:serverID([1-9]\\d*)/terminal', '服务器终端', 'node_status', () => import('./views/AdminServerTerminalView.vue'))),
]

export const router = createRouter({
  history: createWebHistory(),
  strict: true,
  sensitive: true,
  routes,
  scrollBehavior(to, from, saved) {
    if (saved) return saved
    if (to.hash) return { el: to.hash }
    if (to.meta.viewKey !== from.meta.viewKey) return { top: 0 }
  },
})

let viewKey = 0
let filterChange: { from: RouteLocationNormalized; target: string } | undefined
export const failedPage = ref('')
let requestedPage: RouteLocationNormalized

router.beforeEach(to => { requestedPage = to })
router.onError((_error, to) => {
  // A tab can outlive a release and request a page bundle that has been replaced.
  if (to === requestedPage) failedPage.value = to.fullPath
})
router.afterEach((_to, _from, failure) => {
  if (!failure) failedPage.value = ''
})

// A form already showing these filters can update its URL without recreating itself.
export async function replacePageURL(url: string) {
  const from = router.currentRoute.value
  const target = router.resolve(url)
  if (target.path !== from.path || target.fullPath === from.fullPath) return
  const change = { from, target: target.fullPath }
  filterChange = change
  try {
    await router.replace(url)
  } finally {
    if (filterChange === change) filterChange = undefined
  }
}

router.beforeResolve(async (to, from) => {
  if (filterChange?.from === from && filterChange.target === to.fullPath) {
    Object.assign(to.meta, from.meta)
    return
  }
  to.meta.viewKey = ++viewKey
  if (!to.meta.menu) return
  try {
    const me = await api<Me>('me', 'GET', undefined, false)
    if (to.meta.admin && !me.is_admin) {
      to.meta.error = '此页面仅管理员可访问。'
      return
    }
    // Direct requests already passed Go's existence check. Check soft links to
    // individual users and nodes as well, before mounting their editing UI.
    if (to.params.id && from.matched.length) {
      const response = await fetch(to.fullPath, { method: 'HEAD', cache: 'no-store' })
      if (response.redirected && new URL(response.url).pathname === '/login') {
        return { path: '/login', query: { next: to.fullPath }, replace: true }
      }
      if (!response.ok) {
        to.meta.error = response.status === 404 ? '用户或节点不存在。' : '暂时无法访问此页面。'
        return
      }
    }
    to.meta.me = me
  } catch (err) {
    if (err instanceof APIError && err.status === 401) {
      return { path: '/login', query: { next: to.fullPath }, replace: true }
    }
    to.meta.error = err instanceof Error ? err.message : '暂时无法验证登录状态。'
  }
})
