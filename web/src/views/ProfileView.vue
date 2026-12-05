<script setup lang="ts">
import { computed, ref } from 'vue'
import PageContent from '../PageContent.vue'
import PageHeader from '../PageHeader.vue'
import AutoRenewCard from '../AutoRenewCard.vue'
import Icon from '../Icon.vue'
import { usePage } from '../page'
import { yuan, dateText } from '../commerce'
import { api, bytes, quotaText, limitText, type User } from '../api'

const profile = ref<User | null>(null)
const { me, loading, error } = usePage(async () => {
  profile.value = (await api<User[]>('profile'))[0] || null
}, { interval: 5000 })

const plan = computed(() => (profile.value?.plan_id ? profile.value : null))
const usedPercent = computed(() => {
  const p = profile.value
  if (!p?.plan_id || p.quota_bytes <= 0) return null
  return Math.min(100, Math.round((p.traffic_bytes / p.quota_bytes) * 1000) / 10)
})
const quotaUnlimited = computed(() => Boolean(profile.value?.plan_id) && (profile.value?.quota_bytes ?? 0) < 0)

const links = [
  { to: '/forward_rules', label: '转发规则', icon: 'switch', desc: '管理接入与出口' },
  { to: '/shop', label: '商城', icon: 'shop', desc: '购买或续费套餐' },
  { to: '/orders', label: '我的订单', icon: 'orders', desc: '查看充值与购买' },
  { to: '/node_status', label: '节点状态', icon: 'activity', desc: '实时负载与在线率' },
]
</script>

<template>
  <PageContent :loading="loading" :error="error">
    <PageHeader title="个人中心" description="账号、套餐与额度概览" />
    <div class="profile-grid">
      <section class="surface">
        <div class="section-header">
          <strong>当前套餐</strong>
          <RouterLink class="text-link" to="/shop">{{ plan ? '续费或升级' : '选购套餐' }}</RouterLink>
        </div>
        <div class="section-body">
          <div class="plan-title">
            <h2>{{ plan?.plan_name || '未分配套餐' }}</h2>
            <span v-if="plan && plan.plan_enabled != null" class="status-badge" :class="plan.plan_enabled ? 'healthy' : 'muted'">
              {{ plan.plan_enabled ? '生效中' : '已停用' }}
            </span>
          </div>

          <dl v-if="plan" class="plan-meta">
            <div><dt>到期时间</dt><dd>{{ plan.expires_at ? dateText(plan.expires_at) : '永不到期' }}</dd></div>
            <div><dt>下次流量重置</dt><dd>{{ dateText(plan.next_reset_at, '无自动重置') }}</dd></div>
          </dl>

          <div v-if="plan" class="quota">
            <div class="quota-head">
              <span>已用流量</span>
              <span class="quota-value">
                <strong>{{ bytes(plan.traffic_bytes) }}</strong>
                <span v-if="quotaUnlimited"> · 不限额</span>
                <span v-else> / {{ quotaText(plan.quota_bytes) }}</span>
              </span>
            </div>
            <div class="quota-track" role="progressbar" aria-label="流量额度使用"
              :aria-valuenow="usedPercent ?? undefined" aria-valuemin="0" aria-valuemax="100">
              <span class="quota-fill" :class="{ high: (usedPercent ?? 0) >= 85 }" :style="{ width: (usedPercent ?? 0) + '%' }" />
            </div>
            <p v-if="plan.actual_traffic_bytes != null" class="field-tip">
              实际传输流量 {{ bytes(plan.actual_traffic_bytes) }}
            </p>
          </div>

          <div v-if="plan" class="limit-chips">
            <span class="meta-chip">每节点限速 {{ limitText(plan.speed_mbps, 'Mbps') }}</span>
            <span class="meta-chip">规则上限 {{ limitText(plan.max_rules) }}</span>
            <span class="meta-chip">连接上限 {{ limitText(plan.max_connections) }}</span>
            <span class="meta-chip">IP 上限 {{ limitText(plan.ip_limit) }}</span>
          </div>
          <p v-else class="field-tip">尚未分配套餐，购买后即可使用转发规则。</p>
        </div>
      </section>

      <section class="surface">
        <div class="section-header"><strong>账户</strong></div>
        <div class="section-body">
          <div class="account-row">
            <div class="account-avatar"><Icon name="user" /></div>
            <div class="account-identity">
              <strong>{{ me?.username }}</strong>
              <span>{{ me?.is_admin ? '管理员' : '普通用户' }}</span>
            </div>
          </div>
          <div class="balance-row">
            <span>钱包余额</span>
            <strong>{{ yuan(profile?.balance_cents || 0) }} <small>元</small></strong>
          </div>
          <RouterLink class="balance-action" to="/shop">前往商城充值</RouterLink>
        </div>
      </section>
    </div>

    <nav class="quick-links" aria-label="快捷入口">
      <RouterLink v-for="link in links" :key="link.to" :to="link.to" class="quick-link">
        <Icon :name="link.icon" />
        <span><strong>{{ link.label }}</strong><small>{{ link.desc }}</small></span>
        <Icon name="chevron-right" class="quick-chevron" />
      </RouterLink>
    </nav>

    <AutoRenewCard />
  </PageContent>
</template>

<style scoped>
.profile-grid {
  display: grid; grid-template-columns: minmax(0, 1.6fr) minmax(0, 1fr); gap: 16px;
}
.plan-title { display: flex; align-items: center; gap: 10px; margin-bottom: 14px; }
.plan-title h2 { margin: 0; font-size: 18px; font-weight: 600; }
.plan-meta { display: flex; flex-wrap: wrap; gap: 8px 32px; margin: 0 0 18px; font-size: 12px; }
.plan-meta div { display: flex; flex-direction: column; gap: 2px; }
.plan-meta dt { color: var(--muted-foreground); }
.plan-meta dd { margin: 0; font-weight: 500; }
.quota { margin-bottom: 14px; }
.quota-head { display: flex; justify-content: space-between; gap: 12px; font-size: 12px; color: var(--muted-foreground); margin-bottom: 8px; }
.quota-value { color: var(--muted-foreground); }
.quota-value strong { color: var(--foreground); font-weight: 600; font-variant-numeric: tabular-nums; }
.quota-track { height: 8px; border-radius: 20px; background: var(--muted); overflow: hidden; }
.quota-fill { display: block; height: 100%; border-radius: 20px; background: var(--foreground); transition: width .3s ease; }
.quota-fill.high { background: var(--el-color-warning); }
.limit-chips { display: flex; flex-wrap: wrap; gap: 6px; }
.account-row { display: flex; align-items: center; gap: 12px; margin-bottom: 18px; }
.account-avatar {
  display: grid; place-items: center; width: 40px; height: 40px; border-radius: 50%;
  background: var(--muted); color: var(--muted-foreground);
}
.account-identity { display: flex; flex-direction: column; }
.account-identity strong { font-size: 14px; }
.account-identity span { font-size: 11px; color: var(--muted-foreground); }
.balance-row {
  display: flex; align-items: baseline; justify-content: space-between;
  padding: 14px 0; border-top: 1px solid var(--border); border-bottom: 1px solid var(--border);
  font-size: 12px; color: var(--muted-foreground);
}
.balance-row strong { font-size: 22px; font-weight: 600; color: var(--foreground); font-variant-numeric: tabular-nums; }
.balance-row small { font-size: 12px; font-weight: 400; color: var(--muted-foreground); }
.balance-action {
  display: block; margin-top: 14px; padding: 9px; text-align: center;
  border: 1px solid var(--border); border-radius: var(--radius); font-size: 12px; font-weight: 500;
}
.balance-action:hover { background: var(--muted); }
.quick-links {
  display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
  gap: 12px; margin: 16px 0;
}
.quick-link {
  display: flex; align-items: center; gap: 10px; padding: 14px 16px;
  border: 1px solid var(--border); border-radius: var(--radius-lg); background: var(--surface);
  transition: border-color .12s, background .12s;
}
.quick-link:hover { border-color: var(--border-strong); background: var(--muted); }
.quick-link > .ui-icon:first-child { color: var(--muted-foreground); }
.quick-link span { display: flex; flex-direction: column; min-width: 0; }
.quick-link strong { font-size: 13px; font-weight: 550; }
.quick-link small { font-size: 11px; color: var(--muted-foreground); }
.quick-chevron { margin-left: auto; color: var(--muted-foreground); }
@media (max-width: 900px) {
  .profile-grid { grid-template-columns: 1fr; }
}
</style>
