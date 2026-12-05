<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { api } from '../api'
import CaptchaInput from '../CaptchaInput.vue'
import Icon from '../Icon.vue'
import { applyTheme, site } from '../site'
import mark from '../assets/brand/fast-n3-mark.svg?no-inline'

const router = useRouter()
const config = ref<{ enabled: boolean; email_verification?: boolean; captcha_mode: string; force_invite: boolean; terms_url: string; privacy_url: string } | null>(null)
const error = ref(''), busy = ref(false), sending = ref(false)
const form = reactive({
  email: '', password: '', confirm_password: '', email_code: '', verification_id: '',
  invite_code: new URLSearchParams(location.search).get('code') || '',
})
const captcha = ref({ id: '', answer: '' })
const captchaInput = ref<{ refresh(): Promise<void> }>()
const seconds = ref(0)
const termsAccepted = ref(false)
const dark = ref(document.documentElement.classList.contains('dark'))
const emailRequired = computed(() => config.value?.email_verification ?? true)
let timer: ReturnType<typeof setInterval> | undefined
let disposed = false
onUnmounted(() => { disposed = true; if (timer) clearInterval(timer) })
watch(() => form.email, () => { form.verification_id = ''; form.email_code = '' })
onMounted(async () => {
  try { config.value = await api('registration') } catch (e) { error.value = (e as Error).message }
})
function toggleTheme() { dark.value = !dark.value; applyTheme(dark.value) }
async function sendCode() {
  if (sending.value || seconds.value) return
  sending.value = true
  try {
    const result = await api<{ verification_id: string; retry_after: number }>('registration/email-code', 'POST', {
      email: form.email, captcha_id: captcha.value.id, captcha: captcha.value.answer, invite_code: form.invite_code,
    })
    if (disposed) return
    form.verification_id = result.verification_id
    seconds.value = result.retry_after
    if (timer) clearInterval(timer)
    timer = setInterval(() => { if (seconds.value > 0) seconds.value--; else if (timer) clearInterval(timer) }, 1000)
    ElMessage.success('验证码已发送，请查收邮箱')
  } catch (e) {
    if (!disposed) ElMessage.error((e as Error).message)
  } finally {
    sending.value = false
    await captchaInput.value?.refresh()
  }
}
async function register() {
  if (busy.value) return
  if ((config.value?.terms_url || config.value?.privacy_url) && !termsAccepted.value) { ElMessage.error('请先阅读并同意站点条款'); return }
  if (config.value?.force_invite && !form.invite_code.trim()) { ElMessage.error('请填写邀请码'); return }
  if (form.password !== form.confirm_password) { ElMessage.error('两次输入的密码不一致'); return }
  if (emailRequired.value && !form.verification_id) { ElMessage.error('请先获取邮箱验证码'); return }
  busy.value = true
  try {
    await api('register', 'POST', { ...form, ...(!emailRequired.value ? { captcha_id: captcha.value.id, captcha: captcha.value.answer } : {}) })
    if (disposed) return
    ElMessage.success('注册成功，请登录')
    await router.push({ path: '/login', query: { email: form.email } })
  } catch (e) {
    if (!disposed) {
      ElMessage.error((e as Error).message)
      if (!emailRequired.value) await captchaInput.value?.refresh()
    }
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <main class="auth-page">
    <aside class="auth-art" aria-hidden="true">
      <div class="auth-art-inner">
        <p class="auth-art-eyebrow">{{ site.name }}</p>
        <h2 class="auth-art-title">创建账号，开始使用</h2>
        <p class="auth-art-text">注册后即可配置转发规则、选购套餐并查看实时节点状态。</p>
      </div>
    </aside>

    <section class="auth-panel">
      <button type="button" class="icon-button auth-theme" :aria-label="dark ? '切换浅色模式' : '切换深色模式'" @click="toggleTheme">
        <Icon :name="dark ? 'sun' : 'moon'" />
      </button>

      <div class="auth-card auth-card-wide">
        <img class="brand-logo brand-logo--large auth-brandline" :src="mark" alt="" width="44" height="44">
        <div>
          <h1>注册账号</h1>
          <p class="auth-sub">{{ site.name }}</p>
        </div>

        <el-alert v-if="error" :title="error" type="error" :closable="false" />
        <p v-else-if="config && !config.enabled" class="auth-alt">此站点未开放注册，请联系管理员。</p>

        <el-form v-else-if="config?.enabled" label-position="top" @submit.prevent="register">
          <el-form-item label="电子邮件">
            <el-input v-model="form.email" type="email" size="large" autocomplete="username" maxlength="254" />
          </el-form-item>
          <div class="auth-row">
            <el-form-item label="密码">
              <el-input v-model="form.password" type="password" show-password size="large" autocomplete="new-password" placeholder="12–72 字节" />
            </el-form-item>
            <el-form-item label="确认密码">
              <el-input v-model="form.confirm_password" type="password" show-password size="large" autocomplete="new-password" />
            </el-form-item>
          </div>
          <CaptchaInput ref="captchaInput" v-model="captcha" endpoint="registration/captcha" :mode="config.captcha_mode" />
          <el-form-item v-if="emailRequired" label="邮箱验证码">
            <el-input v-model="form.email_code" size="large" maxlength="6" inputmode="numeric" autocomplete="one-time-code">
              <template #append>
                <el-button :loading="sending" :disabled="seconds > 0 || !form.email" @click="sendCode">
                  {{ seconds ? seconds + ' 秒' : '发送验证码' }}
                </el-button>
              </template>
            </el-input>
          </el-form-item>
          <el-form-item :label="config.force_invite ? '邀请码' : '邀请码（可选）'" :required="config.force_invite">
            <el-input v-model="form.invite_code" size="large" maxlength="128" />
          </el-form-item>
          <div v-if="config.terms_url || config.privacy_url" class="registration-terms">
            <el-checkbox v-model="termsAccepted">
              <span>我已阅读并同意
                <a v-if="config.terms_url" class="text-link" :href="config.terms_url" target="_blank" rel="noopener noreferrer" @click.stop>用户条款</a>
                <span v-if="config.terms_url && config.privacy_url"> 和 </span>
                <a v-if="config.privacy_url" class="text-link" :href="config.privacy_url" target="_blank" rel="noopener noreferrer" @click.stop>隐私条款</a>
              </span>
            </el-checkbox>
          </div>
          <button type="submit" class="auth-submit" :disabled="busy" :aria-busy="busy">
            {{ busy ? '注册中…' : '注册' }}
          </button>
        </el-form>

        <p class="auth-alt">已有账号？<RouterLink to="/login">返回登录</RouterLink></p>
      </div>
    </section>
  </main>
</template>

<style scoped>
.auth-card-wide { width: min(100%, 420px); }
/* 注册页与登录页共用同一品牌标记，尺寸收到卡片内。 */
.auth-brandline { width: 44px; height: 44px; margin: 0; border-radius: 10px; }
.auth-row { display: grid; grid-template-columns: 1fr 1fr; gap: 0 12px; }
.auth-art-inner {
  position: absolute; inset: auto 0 0 0; padding: clamp(24px, 3vw, 44px);
  background: linear-gradient(to top, rgb(0 0 0 / 0.85), rgb(0 0 0 / 0));
  color: #fafafa;
}
.auth-art-eyebrow { margin: 0 0 8px; font-size: 12px; letter-spacing: .08em; text-transform: uppercase; opacity: .7; }
.auth-art-title { margin: 0 0 10px; font-size: clamp(20px, 2vw, 28px); font-weight: 600; letter-spacing: -0.02em; }
.auth-art-text { margin: 0; font-size: 13px; line-height: 1.7; max-width: 34ch; opacity: .8; }
.registration-terms { margin: 2px 0 18px; }
@media (max-width: 520px) {
  .auth-row { grid-template-columns: 1fr; }
}
</style>
