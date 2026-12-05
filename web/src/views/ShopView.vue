<script setup lang="ts">
import { computed, onUnmounted, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import PageContent from '../PageContent.vue'
import PageHeader from '../PageHeader.vue'
import Icon from '../Icon.vue'
import { usePage } from '../page'
import { api, quotaText, limitText, type User } from '../api'
import { cycles, yuan, cycleName, dateText, requestKey, openCheckout, type Checkout, type ShopPlan, type Wallet, type Quote } from '../commerce'

const wallet = ref<Wallet | null>(null), plans = ref<ShopPlan[]>([]), profile = ref<User | null>(null)
const selected = reactive<Record<number, string>>({})
const rechargeAmount = ref('100.00'), dialog = ref(false), quote = ref<Quote | null>(null)
const purchaseKey = ref(''), purchaseBusy = ref(false)
const paymentMethod = ref<number | null>(null), recharging = ref(false), rechargeKey = ref(requestKey())

const { loading, error, busy, run, refresh } = usePage(async () => {
  const [w, p, u] = await Promise.all([api<Wallet>('wallet'), api<ShopPlan[]>('shop/plans'), api<User[]>('profile')])
  wallet.value = w
  plans.value = p
  profile.value = u[0] || null
  for (const plan of p) if (!(selected[plan.id] in plan.prices)) selected[plan.id] = cycles.find(c => c.key in plan.prices)?.key || ''
}, { interval: 15000 })

const insufficient = computed(() => quote.value !== null && (wallet.value?.balance_cents || 0) < quote.value.amount_cents)
let disposed = false
onUnmounted(() => { disposed = true })
watch([rechargeAmount, paymentMethod], () => { rechargeKey.value = requestKey() })
watch(() => wallet.value?.payment_channels, methods => {
  if (!methods?.some(m => m.id === paymentMethod.value)) paymentMethod.value = methods?.[0]?.id || null
})

async function recharge() {
  if (recharging.value || !paymentMethod.value) return
  recharging.value = true
  try {
    const result = await api<{ checkout: Checkout; status: string }>('wallet/recharge', 'POST', {
      amount: rechargeAmount.value, payment_method_id: paymentMethod.value, request_key: rechargeKey.value,
    })
    if (disposed) return
    if (result.status === 'paid') {
      await refresh()
      rechargeKey.value = requestKey()
      ElMessage.success('此充值订单已完成')
    } else {
      openCheckout(result.checkout)
    }
  } catch (e) {
    if (!disposed) ElMessage.error((e as Error).message)
  } finally {
    recharging.value = false
  }
}
async function preview(plan: ShopPlan) {
  await run(async () => {
    quote.value = await api<Quote>('shop/quote', 'POST', { plan_id: plan.id, cycle: selected[plan.id] })
    purchaseKey.value = requestKey()
    dialog.value = true
  })
}
async function purchase() {
  if (!quote.value || purchaseBusy.value) return
  purchaseBusy.value = true
  try {
    await api('shop/purchase', 'POST', {
      plan_id: quote.value.plan_id, cycle: quote.value.cycle,
      expected_price_cents: quote.value.amount_cents, expected_epoch: quote.value.epoch, request_key: purchaseKey.value,
    })
    dialog.value = false
    await refresh()
    ElMessage.success('购买成功，套餐已生效，当前周期已用流量已重置')
  } catch (e) {
    ElMessage.error((e as Error).message)
  } finally {
    purchaseBusy.value = false
  }
}
</script>
<template>
  <PageContent :loading="loading" :error="error">
    <PageHeader title="商城" description="充值余额、购买或续费套餐">
      <template #actions>
        <RouterLink class="area-link" to="/orders">我的订单</RouterLink>
      </template>
    </PageHeader>

    <div class="shop-grid">
      <section class="surface">
        <div class="section-header">
          <strong>钱包</strong>
          <span class="field-tip">余额可用于购买与续费</span>
        </div>
        <div class="section-body">
          <div class="wallet-balance">
            <strong>{{ yuan(wallet?.balance_cents || 0) }}</strong><span>元</span>
          </div>
          <div class="recharge-box">
            <h3>充值</h3>
            <el-input v-model="rechargeAmount" inputmode="decimal" :disabled="recharging" aria-label="充值金额">
              <template #prepend>金额</template>
              <template #append>元</template>
            </el-input>
            <p class="field-tip">最小充值金额 {{ yuan(wallet?.minimum_recharge_cents || 1000) }} 元</p>
            <template v-if="wallet?.payment_channels.length">
              <el-radio-group :disabled="recharging" v-model="paymentMethod" aria-label="支付方式">
                <el-radio v-for="method in wallet.payment_channels" :key="method.id" :value="method.id">{{ method.name }}</el-radio>
              </el-radio-group>
              <el-button type="primary" class="full" :loading="recharging" :disabled="!paymentMethod" @click="recharge">立即充值</el-button>
            </template>
            <p v-else class="field-tip">暂无可用支付方式，请联系管理员。</p>
          </div>

          <details v-if="wallet?.entries.length" class="wallet-history">
            <summary>余额明细</summary>
            <el-table :data="wallet.entries">
              <el-table-column label="时间" min-width="160">
                <template #default="{ row }">{{ dateText(row.created_at) }}</template>
              </el-table-column>
              <el-table-column prop="note" label="说明" min-width="160" show-overflow-tooltip />
              <el-table-column label="金额 / 元" width="120" align="right">
                <template #default="{ row }">
                  <span :class="row.amount_cents >= 0 ? 'credit-amount' : 'debit-amount'">{{ row.amount_cents > 0 ? '+' : '' }}{{ yuan(row.amount_cents) }}</span>
                </template>
              </el-table-column>
              <el-table-column label="余额 / 元" width="110" align="right">
                <template #default="{ row }">{{ yuan(row.balance_after_cents) }}</template>
              </el-table-column>
            </el-table>
            <p class="field-tip">显示最近 100 条余额记录。</p>
          </details>
        </div>
      </section>

      <section v-if="profile?.plan_id" class="surface">
        <div class="section-header"><strong>当前套餐 · {{ profile.plan_name }}</strong></div>
        <div class="section-body">
          <dl class="plan-facts">
            <div><dt>到期时间</dt><dd>{{ dateText(profile.expires_at) }}</dd></div>
            <div><dt>下次流量重置</dt><dd>{{ dateText(profile.next_reset_at, '无自动重置') }}</dd></div>
            <div><dt>流量额度</dt><dd>{{ quotaText(profile.quota_bytes) }}</dd></div>
            <div><dt>每节点限速</dt><dd>{{ limitText(profile.speed_mbps, 'Mbps') }}</dd></div>
          </dl>
          <p class="field-tip">同套餐续费保留个人资源设置并立即重置已用流量，放弃当前周期剩余时间；后续未开始的月份仍然保留。</p>
        </div>
      </section>
    </div>
<section class="plans-section">
      <div class="plans-heading">
        <h2>套餐</h2>
        <span class="field-tip">{{ plans.length }} 个在售套餐</span>
      </div>
      <div v-if="!plans.length" class="surface empty-state">
        <span class="empty-icon"><Icon name="layers" /></span>
        <strong>暂无在售套餐</strong>
        <p>管理员上架套餐后会显示在这里。</p>
      </div>
      <div v-else class="shop-plan-grid">
        <article v-for="plan in plans" :key="plan.id" class="shop-plan-card">
          <h3>{{ plan.name }}</h3>
          <div class="shop-plan-content">
            <p v-if="plan.description" class="plan-description">{{ plan.description }}</p>
            <div class="plan-price">
              <span>¥</span>{{ yuan(plan.prices[selected[plan.id]] || 0) }}
              <small>{{ cycleName(selected[plan.id]) }}</small>
            </div>
            <el-select v-model="selected[plan.id]" :aria-label="plan.name + ' 付款周期'">
              <el-option v-for="c in cycles.filter(c => c.key in plan.prices)" :key="c.key" :value="c.key" :label="c.label" />
            </el-select>
            <dl>
              <dt>流量额度</dt><dd>{{ quotaText(plan.quota_bytes) }}</dd>
              <dt>每节点限速</dt><dd>{{ limitText(plan.speed_mbps, 'Mbps') }}</dd>
              <dt>最大规则数</dt><dd>{{ limitText(plan.max_rules) }}</dd>
              <dt>已购 / 上限</dt><dd>{{ plan.purchase_count }} / {{ limitText(plan.purchase_limit) }}</dd>
            </dl>
            <p class="field-tip">{{ selected[plan.id] === 'onetime' ? '永久有效，不自动重置流量；再次购买立即重置。' : '按月重置流量，未用额度不累积。' }}</p>
            <el-button type="primary" class="full"
              :loading="busy"
              :disabled="plan.purchase_limit > 0 && plan.purchase_count >= plan.purchase_limit"
              @click="preview(plan)">
              {{ plan.purchase_limit > 0 && plan.purchase_count >= plan.purchase_limit ? '已达购买上限' : profile?.plan_id === plan.id ? '续费此套餐' : '购买' }}
            </el-button>
          </div>
        </article>
      </div>
    </section>
<el-dialog v-model="dialog" title="确认使用余额购买" width="520px" :close-on-click-modal="!purchaseBusy" :show-close="!purchaseBusy">
      <template v-if="quote">
        <el-descriptions :column="1" border>
          <el-descriptions-item label="套餐">{{ quote.plan_name }}</el-descriptions-item>
          <el-descriptions-item label="付款周期">{{ cycleName(quote.cycle) }}</el-descriptions-item>
          <el-descriptions-item label="扣除余额">{{ yuan(quote.amount_cents) }} 元</el-descriptions-item>
          <el-descriptions-item label="钱包余额">{{ yuan(wallet?.balance_cents || 0) }} 元</el-descriptions-item>
          <el-descriptions-item label="新的到期时间">{{ dateText(quote.expires_at) }}</el-descriptions-item>
          <el-descriptions-item label="下次流量重置">{{ dateText(quote.next_reset_at, '无自动重置') }}</el-descriptions-item>
        </el-descriptions>
        <p class="field-tip">
          购买后立即生效并重置当前周期已用流量。
          {{ quote.replaces_plan ? '这将替换当前套餐，原套餐剩余时长不折抵余额。' : quote.kind === 'renewal' ? '本次续费保留个人额度和限制，放弃当前周期剩余时间，保留后续月份。' : '' }}
        </p>
        <el-alert v-if="insufficient" title="余额不足，请先充值" type="warning" :closable="false" />
      </template>
      <template #footer>
        <el-button :disabled="purchaseBusy" @click="dialog = false">取消</el-button>
        <el-button type="primary" :disabled="insufficient" :loading="purchaseBusy" @click="purchase">确认扣款</el-button>
      </template>
    </el-dialog>
  </PageContent>
</template>
<style scoped>
.shop-grid { display: grid; grid-template-columns: minmax(0, 1.2fr) minmax(0, 1fr); gap: 16px; margin-bottom: 24px; align-items: start; }
.recharge-box { display: flex; flex-direction: column; gap: 10px; padding: 16px; border: 1px solid var(--border); border-radius: var(--radius); }
.recharge-box h3 { margin: 0; font-size: 13px; font-weight: 600; }
.recharge-box .el-radio-group { display: flex; flex-wrap: wrap; gap: 4px 14px; }
.plan-facts { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px 20px; margin: 0 0 12px; font-size: 12px; }
.plan-facts div { display: flex; flex-direction: column; gap: 3px; }
.plan-facts dt { color: var(--muted-foreground); }
.plan-facts dd { margin: 0; font-weight: 500; font-variant-numeric: tabular-nums; }
.plans-heading { display: flex; align-items: baseline; justify-content: space-between; gap: 12px; margin-bottom: 14px; }
.plans-heading h2 { margin: 0; font-size: 15px; font-weight: 600; }
.plans-heading .field-tip { margin: 0; }
.plan-price {
  display: flex; align-items: baseline; gap: 2px;
  font-size: 24px; font-weight: 600; letter-spacing: -0.02em; font-variant-numeric: tabular-nums;
}
.plan-price span { font-size: 15px; font-weight: 500; color: var(--muted-foreground); }
.plan-price small { margin-left: 6px; font-size: 11px; font-weight: 400; color: var(--muted-foreground); }
@media (max-width: 900px) {
  .shop-grid { grid-template-columns: 1fr; }
}
</style>
