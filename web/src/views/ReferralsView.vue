<script setup lang="ts">
import { computed, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { api } from '../api'
import { usePage } from '../page'
import { copyText } from '../clipboard'
import { yuan } from '../commerce'
import PageContent from '../PageContent.vue'
import PageHeader from '../PageHeader.vue'
import Icon from '../Icon.vue'

type Referral = {
  enabled: boolean; eligible?: boolean; message?: string; code?: string; mode?: string
  rate?: string; invited_count?: number; earned_cents?: number
}
const info = ref<Referral | null>(null)
const { loading, error } = usePage(async () => { info.value = await api('referrals') })
const link = computed(() => location.origin + '/register?code=' + encodeURIComponent(info.value?.code || ''))
async function copy(value: string) {
  try { await copyText(value); ElMessage.success('已复制') } catch { ElMessage.error('复制失败，请手动复制') }
}
</script>

<template>
  <PageContent :loading="loading" :error="error">
    <PageHeader title="邀请返利" description="分享邀请链接，获得余额返利">
      <template #actions>
        <RouterLink class="area-link" to="/orders">查看返利订单</RouterLink>
      </template>
    </PageHeader>

    <p v-if="info && !info.enabled" class="surface empty-state">
      <span class="empty-icon"><Icon name="users" /></span>
      <strong>未开启邀请返利</strong>
      <p>站点管理员尚未启用此功能。</p>
    </p>

    <template v-else-if="info">
      <el-alert v-if="!info.eligible" title="管理员已关闭此账号的邀请返利" type="info" :closable="false" />

      <div v-else class="referral-body">
        <div class="stat-grid">
          <div class="stat-card">
            <div class="stat-card-label"><span>已邀请用户</span><Icon name="users" /></div>
            <div class="stat-card-value">{{ info.invited_count || 0 }}</div>
            <div class="stat-card-foot">通过你的链接完成注册</div>
          </div>
          <div class="stat-card">
            <div class="stat-card-label"><span>累计返利</span><Icon name="wallet" /></div>
            <div class="stat-card-value">¥{{ yuan(info.earned_cents || 0) }}</div>
            <div class="stat-card-foot">已计入钱包余额</div>
          </div>
          <div class="stat-card">
            <div class="stat-card-label"><span>返利比例</span><Icon name="stats" /></div>
            <div class="stat-card-value">{{ info.rate }}<small>%</small></div>
            <div class="stat-card-foot">{{ info.mode === 'first' ? '仅首次付费购买返利' : '每次购买及续费均返利' }}</div>
          </div>
        </div>

        <section class="surface invite-card">
          <div class="section-header"><strong>邀请方式</strong></div>
          <div class="section-body">
            <el-form label-position="top">
              <el-form-item label="邀请码">
                <el-input :model-value="info.code" readonly>
                  <template #append>
                    <el-button @click="copy(info!.code!)"><Icon name="copy" />复制</el-button>
                  </template>
                </el-input>
              </el-form-item>
              <el-form-item label="邀请链接">
                <el-input :model-value="link" readonly>
                  <template #append>
                    <el-button @click="copy(link)"><Icon name="copy" />复制</el-button>
                  </template>
                </el-input>
              </el-form-item>
            </el-form>
            <p class="field-tip">返利直接计入余额，并显示在「我的订单」。充值和免费套餐不参与返利。</p>
          </div>
        </section>
      </div>
    </template>
  </PageContent>
</template>

<style scoped>
.referral-body { display: flex; flex-direction: column; gap: 16px; }
.invite-card .el-form-item:last-child { margin-bottom: 4px; }
</style>
