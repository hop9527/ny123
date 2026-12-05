<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { api, type Me } from '../api'
import { safeReturnPath } from '../page'
import { applyTheme, loginBrand } from '../site'
import Icon from '../Icon.vue'
import mark from '../assets/brand/fast-n3-mark.svg?no-inline'
import tunnel from '../assets/brand/login-tunnel.webp'

const dark = ref(document.documentElement.classList.contains('dark'))
function toggleTheme() {
  dark.value = !dark.value
  applyTheme(dark.value)
}
const form = reactive({
  username: new URLSearchParams(location.search).get('email') || '',
  password: '',
})
const busy = ref(false)
const registrationEnabled = ref(false)
onMounted(async () => {
  try {
    registrationEnabled.value = (await api<{ enabled: boolean }>('registration')).enabled
  } catch { /* registration unavailable */ }
})
async function login() {
  if (busy.value) return
  busy.value = true
  try {
    await api<Me>('login', 'POST', form)
    form.password = ''
    let me: Me
    try { me = await api<Me>('me') } catch { throw new Error('登录状态未能保存，请确认浏览器允许本站 Cookie 后重试。') }
    location.assign(safeReturnPath(new URLSearchParams(location.search).get('next'), me.is_admin))
  } catch (e) {
    ElMessage.error((e as Error).message)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <main class="auth-page">
    <aside class="auth-art">
      <img class="auth-photo" :src="tunnel" alt="" width="1122" height="1402" fetchpriority="high">
      <h1 class="auth-brand">
        <img :src="mark" alt="" width="34" height="34">
        <span>{{ loginBrand }}</span>
      </h1>
    </aside>

    <section class="auth-panel">
      <button type="button" class="icon-button auth-theme" :aria-label="dark ? '切换浅色模式' : '切换深色模式'"
        :title="dark ? '切换浅色模式' : '切换深色模式'" @click="toggleTheme">
        <Icon :name="dark ? 'sun' : 'moon'" />
      </button>

      <div class="auth-card">
        <div>
          <h1>登录控制台</h1>
          <p class="auth-sub">使用你的账号访问面板</p>
        </div>
        <el-form label-position="top" @submit.prevent="login">
          <el-form-item label="用户名">
            <el-input v-model="form.username" name="username" size="large" autocomplete="username" autocapitalize="none" :spellcheck="false" />
          </el-form-item>
          <el-form-item label="密码">
            <el-input v-model="form.password" name="password" size="large" type="password" show-password autocomplete="current-password" />
          </el-form-item>
          <button type="submit" class="auth-submit" :disabled="busy" :aria-busy="busy">
            {{ busy ? '登录中…' : '登录' }}
          </button>
        </el-form>
        <p v-if="registrationEnabled" class="auth-alt">
          还没有账号？<RouterLink to="/register">注册账号</RouterLink>
        </p>
      </div>
    </section>
  </main>
</template>
