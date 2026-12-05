<script setup lang="ts">
import { ElMessage } from 'element-plus'
import { computed, onUnmounted, ref } from 'vue'
import PageContent from '../PageContent.vue'
import PageHeader from '../PageHeader.vue'
import Icon from '../Icon.vue'
import { usePage } from '../page'
import { api } from '../api'
import { yuan, cycleName, dateText, openCheckout, type Checkout } from '../commerce'

type Order = {
  payment_method_name: string; can_pay: boolean; id: number; order_no: string; kind: string
  plan_name: string; cycle: string; amount_cents: number; status: string
  created_at: string; paid_at: string | null
  snapshot: { automatic?: boolean; expires_at?: string | null; next_reset_at?: string | null; note?: string }
}

const orders = ref<Order[]>([]), total = ref(0), page = ref(1)
const detail = ref<Order | null>(null), dialog = ref(false)
const hasPayableOrders = computed(() => orders.value.some(order => order.can_pay))
const payableCount = computed(() => orders.value.filter(order => order.can_pay).length)

const { loading, error, refresh } = usePage(async () => {
  const data = await api<{ items: Order[]; total: number }>(`orders?page=${page.value}`)
  orders.value = data.items
  total.value = data.total
}, { interval: 15000 })

function show(o: Order) { detail.value = o; dialog.value = true }
function kind(o: Order) {
  if (o.kind === 'renewal' && o.snapshot?.automatic) return '自动续费'
  return o.kind === 'rebate' ? '邀请返利' : o.kind === 'recharge' ? '余额充值' : o.kind === 'renewal' ? '套餐续费' : '套餐购买'
}
function statusLabel(status: string) {
  return status === 'paid' ? '已完成' : status === 'pending' ? '待支付' : '已取消'
}
function statusClass(status: string) {
  return status === 'paid' ? 'healthy' : status === 'pending' ? 'warning' : 'muted'
}

const returned = new URLSearchParams(location.search).has('payment')
const paying = ref(0)
let disposed = false
onUnmounted(() => { disposed = true })

async function pay(order: Order) {
  if (paying.value) return
  paying.value = order.id
  try {
    const result = await api<{ checkout: Checkout; status: string }>(`orders/${order.id}/pay`, 'POST', {})
    if (disposed) return
    if (result.status === 'paid') { await refresh(); ElMessage.success('充值订单已完成') }
    else openCheckout(result.checkout)
  } catch (e) {
    if (!disposed) ElMessage.error((e as Error).message)
  } finally {
    paying.value = 0
  }
}
</script>

<template>
  <PageContent :loading="loading" :error="error">
    <PageHeader title="我的订单" description="充值、套餐购买与返利记录">
      <template #actions>
        <RouterLink class="area-link" to="/shop">前往商城</RouterLink>
        <el-button @click="refresh"><Icon name="refresh" />刷新</el-button>
      </template>
    </PageHeader>

    <el-alert v-if="returned" class="order-notice" type="info" :closable="false"
      title="已从支付页面返回，到账以付款通知为准；未完成的订单会自动刷新。" />

    <section class="surface">
      <div class="data-toolbar">
        <span class="order-total">共 {{ total }} 笔订单</span>
        <span v-if="payableCount" class="status-badge warning">{{ payableCount }} 笔待支付</span>
        <span class="toolbar-spacer" />
        <span class="field-tip">每页 20 条</span>
      </div>

      <el-table :data="orders" empty-text="暂无订单记录">
        <el-table-column label="订单号" min-width="230">
          <template #default="{ row }">
            <button type="button" class="order-no" @click="show(row)">{{ row.order_no }}</button>
          </template>
        </el-table-column>
        <el-table-column label="类型" width="100">
          <template #default="{ row }">{{ kind(row) }}</template>
        </el-table-column>
        <el-table-column label="内容" min-width="180">
          <template #default="{ row }">
            <span v-if="row.kind === 'rebate'">{{ row.plan_name }} · 邀请返利</span>
            <span v-else-if="row.kind === 'recharge'">{{ row.payment_method_name || '管理员充值' }}</span>
            <span v-else>{{ row.plan_name }} · {{ cycleName(row.cycle) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="金额 / 元" width="110" align="right">
          <template #default="{ row }">
            <span class="order-amount">{{ row.kind === 'rebate' ? '+' : '' }}{{ yuan(row.amount_cents) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="100">
          <template #default="{ row }">
            <span class="status-badge" :class="statusClass(row.status)">{{ statusLabel(row.status) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="创建时间" min-width="170">
          <template #default="{ row }">{{ dateText(row.created_at) }}</template>
        </el-table-column>
        <el-table-column v-if="hasPayableOrders" label="操作" fixed="right" width="100" align="center">
          <template #default="{ row }">
            <el-button v-if="row.can_pay" link type="primary" :loading="paying === row.id" @click="pay(row)">继续支付</el-button>
          </template>
        </el-table-column>
      </el-table>

      <div class="order-pagination">
        <el-pagination v-model:current-page="page" :page-size="20" :total="total"
          layout="prev, pager, next, total" @current-change="refresh" />
      </div>
    </section>

    <el-dialog v-model="dialog" title="订单详情" width="540px" class="managed-form-dialog">
      <el-descriptions v-if="detail" :column="1" border>
        <el-descriptions-item label="订单号">{{ detail.order_no }}</el-descriptions-item>
        <el-descriptions-item label="类型">{{ kind(detail) }}</el-descriptions-item>
        <el-descriptions-item label="金额">{{ detail.kind === 'rebate' ? '+' : '' }}{{ yuan(detail.amount_cents) }} 元</el-descriptions-item>
        <el-descriptions-item label="状态">{{ statusLabel(detail.status) }}</el-descriptions-item>
        <el-descriptions-item label="完成时间">{{ dateText(detail.paid_at, '尚未完成') }}</el-descriptions-item>
        <el-descriptions-item v-if="detail.kind === 'rebate'" label="说明">邀请返利，已计入余额</el-descriptions-item>
        <template v-else-if="detail.kind !== 'recharge'">
          <el-descriptions-item label="套餐">{{ detail.plan_name }} · {{ cycleName(detail.cycle) }}</el-descriptions-item>
          <el-descriptions-item label="购买时预计到期">{{ dateText(detail.snapshot.expires_at) }}</el-descriptions-item>
          <el-descriptions-item label="购买时下次重置">{{ dateText(detail.snapshot.next_reset_at, '无自动重置') }}</el-descriptions-item>
        </template>
        <el-descriptions-item v-else label="充值备注">{{ detail.snapshot.note }}</el-descriptions-item>
      </el-descriptions>
    </el-dialog>
  </PageContent>
</template>

<style scoped>
.order-notice { margin-bottom: 14px; }
.order-total { font-size: 12px; color: var(--muted-foreground); }
.order-no {
  border: 0; background: transparent; padding: 0;
  font-family: var(--font-mono); font-size: 12px; color: var(--foreground); text-align: left;
}
.order-no:hover { text-decoration: underline; text-underline-offset: 2px; }
.order-amount { font-variant-numeric: tabular-nums; font-weight: 500; }
.order-pagination { display: flex; justify-content: flex-end; padding: 14px 16px; border-top: 1px solid var(--border); }
@media (max-width: 700px) {
  .order-pagination { justify-content: flex-start; }
}
</style>
