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
const form = reactive({username:new URLSearchParams(location.search).get('email')||'',password:''}), busy = ref(false),registrationEnabled=ref(false)
onMounted(async()=>{try{registrationEnabled.value=(await api<{enabled:boolean}>('registration')).enabled}catch{/* registration unavailable */}})
async function login() {
 if (busy.value) return
 busy.value=true
 try {
  await api<Me>('login','POST',form)
  form.password=''
  let me: Me
  try { me=await api<Me>('me') } catch { throw new Error('登录状态未能保存，请确认浏览器允许本站 Cookie 后重试。') }
  location.assign(safeReturnPath(new URLSearchParams(location.search).get('next'),me.is_admin))
 } catch(e) { ElMessage.error((e as Error).message) } finally { busy.value=false }
}
</script>
<template>
  <main class="sign-in">
    <header class="sign-in-art">
      <img class="sign-in-photo" :src="tunnel" alt="" width="1122" height="1402" fetchpriority="high">
      <h1 class="sign-in-brand">
        <img :src="mark" alt="" width="54" height="54">
        <span>{{ loginBrand }}</span>
      </h1>
    </header>
    <section class="sign-in-panel" aria-labelledby="login-heading">
      <button type="button" class="sign-in-theme" :aria-label="dark ? '切换浅色模式' : '切换深色模式'"
        :title="dark ? '切换浅色模式' : '切换深色模式'" @click="toggleTheme">
        <Icon :name="dark ? 'sun' : 'moon'" />
      </button>
      <div class="sign-in-fields">
        <h2 id="login-heading">登录控制台</h2>
        <el-form label-position="top" @submit.prevent="login">
          <el-form-item label="用户名">
            <el-input v-model="form.username" name="username" autocomplete="username" autocapitalize="none" :spellcheck="false" />
          </el-form-item>
          <el-form-item label="密码">
            <el-input v-model="form.password" name="password" type="password" show-password autocomplete="current-password" />
          </el-form-item>
          <button type="submit" class="sign-in-submit" :disabled="busy" :aria-busy="busy">
            {{ busy ? '登录中…' : '登录' }}
            <span v-if="!busy" class="submit-arrow" aria-hidden="true">→</span>
          </button>
        </el-form>
        <RouterLink v-if="registrationEnabled" class="sign-in-register" to="/register">注册账号</RouterLink>
      </div>
    </section>
  </main>
</template>

<style scoped>
.sign-in {
  --paper: #faf9f6;
  --ink: #232622;
  --secondary: #535950;
  --line: #b8bcb3;
  --field: #fff;
  --action: var(--el-color-primary);
  --action-text: #fff;
  --action-hover: var(--el-color-primary-dark-2);
  --focus: var(--el-color-primary);
  position: relative;
  display: grid;
  grid-template-columns: minmax(0, 1.12fr) minmax(0, 1fr);
  min-height: 100vh;
  min-height: 100svh;
  padding: clamp(12px, 1.45vw, 24px);
  background: var(--paper);
  color: var(--ink);
}
.dark .sign-in {
  --paper: var(--page-bg);
  --ink: #f2f2ec;
  --secondary: #c5c8bf;
  --line: #535a56;
  --field: var(--el-fill-color-lighter);
  --action: var(--el-color-warning);
  --action-text: #201c17;
  --action-hover: var(--el-color-warning-dark-2);
  --focus: var(--el-color-warning);
}
.sign-in-art { position: relative; min-width: 0; isolation: isolate; overflow: hidden; border-radius: 5px; background: #172020; }
.sign-in-photo { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; object-position: 59% 66%; }
.sign-in-brand {
  position: relative;
  display: flex;
  align-items: center;
  gap: 14px;
  margin: 0;
  padding: clamp(24px, 3.7vw, 66px);
  color: #fff;
  font: italic 700 clamp(40px, 4.1vw, 68px)/1 Arial, sans-serif;
  letter-spacing: -.055em;
}
.sign-in-brand img { width: .94em; height: .94em; }
.sign-in-panel { position: relative; display: grid; align-items: center; justify-items: center; padding: 85px clamp(28px, 4.5vw, 88px); }
.sign-in-theme {
  position: absolute; top: 6px; right: 6px;
  display: grid; place-items: center; width: 44px; height: 44px;
  border: 0; border-radius: 50%; color: var(--secondary); background: transparent;
}
.sign-in-theme:hover { color: var(--ink); background: var(--field); }
.sign-in-theme .ui-icon { width: 19px; height: 19px; }
.sign-in-fields { width: min(100%, 380px); }
.sign-in-fields h2 { margin: 0 0 40px; color: var(--ink); font-size: clamp(30px, 2.7vw, 44px); font-weight: 650; line-height: 1.25; }
.sign-in-fields :deep(.el-form-item) { margin-bottom: 22px; }
.sign-in-fields :deep(.el-form-item__label) { color: var(--secondary); font-size: 14px; font-weight: 550; margin-bottom: 8px; }
.sign-in-fields :deep(.el-input__wrapper) {
  min-height: 48px; padding-inline: 14px; border-radius: 5px; background: var(--field);
  box-shadow: inset 0 0 0 1px var(--line);
}
.sign-in-fields :deep(.el-input__wrapper:hover) { box-shadow: inset 0 0 0 1px var(--secondary); }
.sign-in-fields :deep(.el-input__wrapper.is-focus) { box-shadow: inset 0 0 0 2px var(--focus); }
.sign-in-fields :deep(.el-input__inner) { color: var(--ink); font-size: 16px; }
.sign-in-fields :deep(.el-input__suffix) { color: var(--secondary); }
.sign-in-submit {
  position: relative; width: 100%; height: 48px; margin-top: 6px; border: 0; border-radius: 5px;
  color: var(--action-text); background: var(--action); font-size: 15px; font-weight: 650;
}
.sign-in-submit:enabled:is(:hover,:focus-visible,:active) { color: var(--action-text); background: var(--action-hover); }
.sign-in-submit:disabled { opacity: .75; cursor: wait; }
.submit-arrow { position: absolute; top: 50%; right: 17px; transform: translateY(-50%); font: 22px/1 Arial, sans-serif; }
.sign-in-register { display: inline-block; margin-top: 24px; color: var(--secondary); text-decoration: underline; text-underline-offset: 4px; }
.sign-in-register:hover { color: var(--ink); }
html:not(.dark) .sign-in-register { color: var(--action); }
html:not(.dark) .sign-in-register:hover { color: var(--action-hover); }
.sign-in :is(button,a):focus-visible { outline: 2px solid var(--focus); outline-offset: 3px; }
@media (max-width: 720px) {
  .sign-in { grid-template-columns: 1fr; grid-template-rows: auto 1fr; padding: 10px; }
  .sign-in-art { height: clamp(128px, 26svh, 230px); }
  .sign-in-photo { object-position: center 71%; }
  .sign-in-brand { gap: 10px; padding: 20px; font-size: 36px; }
  .sign-in-panel { align-items: start; padding: 40px clamp(14px, 5vw, 36px) 36px; }
  .sign-in-theme { top: 10px; right: 0; }
  .sign-in-fields h2 { margin-bottom: 28px; font-size: 29px; }
}
</style>
