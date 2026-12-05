<script setup lang="ts">
import { copyText } from '../clipboard'
import { computed, onUnmounted, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import PageContent from '../PageContent.vue'
import PageHeader from '../PageHeader.vue'
import { usePage } from '../page'
import { api } from '../api'
import { loadSite } from '../site'
import { shortVersion, versionManifestURL, type UpdateInfo } from '../source-version'

type SMTP = {
  host: string
  port: number
  security: string
  username: string
  password: string
  from: string
  from_name: string
}
type TelegramSettings = {
  enabled: boolean
  token: string
  admin_ids: number[]
  notification_chat_ids: number[]
  statistics_days: number
}
type Settings = {
  telegram: TelegramSettings
  registration_email_verification: boolean
  force_invite: boolean
  terms_url: string
  privacy_url: string
  registration_enabled: boolean
  captcha_mode: string
  smtp: SMTP
  referral_enabled: boolean
  referral_mode: string
  referral_rate: string
  site_name: string
  copyright_number: string
  panel_url: string
  agent_host: string
  agent_port: number
  agent_transport: string
  installer_url: string
  release_base_url: string
  agent_version: string
  install_token_minutes: number
  proxy_trusted_cidrs: string[]
  proxy_nyanpass_compat: boolean
  target_deny_cidrs: string[]
}

const form = reactive<Settings>({
  telegram: { enabled: false, token: '', admin_ids: [], notification_chat_ids: [], statistics_days: 7 },
  registration_email_verification: true,
  force_invite: false,
  terms_url: '',
  privacy_url: '',
  registration_enabled: false,
  captcha_mode: 'image',
  smtp: { host: '', port: 587, security: 'starttls', username: '', password: '', from: '', from_name: '' },
  referral_enabled: false,
  referral_mode: 'first',
  referral_rate: '15',
  site_name: 'Nekopass',
  copyright_number: '',
  panel_url: '',
  agent_host: '',
  agent_port: 9443,
  agent_transport: 'tls',
  installer_url: 'auto',
  release_base_url: 'auto',
  agent_version: 'latest',
  install_token_minutes: 30,
  proxy_trusted_cidrs: [],
  proxy_nyanpass_compat: false,
  target_deny_cidrs: [],
})
watch(() => form.referral_enabled, value => { if (!value) form.force_invite = false })

const proxyTrustText = ref('')
const targetDenyText = ref('')
const telegramAdmins = ref('')
const telegramChats = ref('')
const telegramStatus = ref<{ state: string; username?: string; error?: string } | null>(null)
const telegramStates: Record<string, string> = {
  disabled: '已关闭',
  not_configured: '未配置',
  starting: '正在连接',
  connected: '已连接',
  error: '连接异常',
}

function telegramIDs(text: string, positive: boolean) {
  const values = text.split(/[,\s]+/).filter(Boolean).map(value => {
    if (!/^-?[0-9]+$/.test(value)) throw new Error('Telegram ID 须为数字，不使用 @用户名')
    const id = Number(value)
    if (!Number.isSafeInteger(id) || id === 0 || Math.abs(id) > 4503599627370495 || (positive && id < 0)) {
      throw new Error('Telegram ID 无效')
    }
    return id
  })
  return [...new Set(values)]
}
const cidrs = (text: string) => text.split(/[,\s]+/).filter(Boolean)

const updateInfo = ref<UpdateInfo | null>(null)
const checkingUpdate = ref(false)
async function checkUpdate() {
  checkingUpdate.value = true
  try {
    updateInfo.value = await api<UpdateInfo>('admin/updates')
  } catch (e) {
    updateInfo.value = null
    ElMessage.error((e as Error).message)
  } finally {
    checkingUpdate.value = false
  }
}

type PanelUpdateStatus = {
  supported: boolean
  current_version: string
  task: { version: string; state: string; error?: string } | null
}
const panelStatus = ref<PanelUpdateStatus | null>(null)
const submittingUpdate = ref(false)
const updating = computed(() => panelStatus.value?.task?.state === 'queued' || panelStatus.value?.task?.state === 'running')
const updateText: Record<string, string> = {
  queued: '等待更新',
  running: '正在更新，面板可能短暂重启',
  completed: '更新完成',
  failed: '更新失败',
}

let updateTimer: ReturnType<typeof setTimeout> | undefined
let stopped = false
let updatingBeforePoll = false
onUnmounted(() => {
  stopped = true
  if (updateTimer) clearTimeout(updateTimer)
})

async function pollPanelUpdate() {
  if (stopped) return
  try {
    panelStatus.value = await api<PanelUpdateStatus>('admin/updates/panel')
    if (stopped) return
    if (panelStatus.value.task?.state === 'completed' && updatingBeforePoll) {
      ElMessage.success('面板更新完成')
      updateTimer = setTimeout(() => { if (!stopped) location.reload() }, 1200)
      return
    }
  } catch {
    /* Retry while the service restarts. */
  }
  if (!stopped && updating.value) {
    updateTimer = setTimeout(() => {
      updatingBeforePoll = true
      void pollPanelUpdate()
    }, 2000)
  }
}

async function updatePanel() {
  submittingUpdate.value = true
  try {
    const info = await api<NonNullable<typeof updateInfo.value>>('admin/updates')
    updateInfo.value = info
    if (stopped) return
    if (!info.update_available) {
      ElMessage.info('已是最新版本')
      return
    }
    await ElMessageBox.confirm(
      `将部署 ${shortVersion(info.latest.version)}。面板会短暂重启，已接入源码更新的启用节点随后也会重启，转发连接可能中断。`,
      '更新面板和节点',
      { confirmButtonText: '部署更新', cancelButtonText: '取消' },
    )
    if (stopped) return
    const task = await api<NonNullable<PanelUpdateStatus['task']>>('admin/updates/panel', 'POST', { version: info.latest.version })
    panelStatus.value = { supported: true, current_version: info.current_version, task }
    updatingBeforePoll = true
    ElMessage.success('更新任务已提交')
    void pollPanelUpdate()
  } catch (e) {
    if (e instanceof Error) ElMessage.error(e.message)
  } finally {
    submittingUpdate.value = false
  }
}

const activeTab = ref('site')
const listener = ref<{ address: string; mode: string } | null>(null)
const hasKey = ref(false)
const customKey = ref('')
const shownKey = ref('')
const keyDialog = ref(false)
type TelegramTest = {
  sent: number
  failed: number
  results: { chat_id: number; current_chat_id?: number; chat_type?: string; sent: boolean; error?: string }[]
}
const telegramTest = ref<TelegramTest | null>(null)

async function sendTelegramTest() {
  await run(async () => {
    telegramTest.value = null
    telegramTest.value = await api<TelegramTest>('admin/settings/telegram/test', 'POST', {
      telegram: { ...form.telegram, admin_ids: telegramIDs(telegramAdmins.value, true), notification_chat_ids: telegramIDs(telegramChats.value, false) },
    })
    const result = telegramTest.value
    if (result.failed) ElMessage.warning(`测试完成：成功 ${result.sent} 个，失败 ${result.failed} 个`)
    else ElMessage.success(`测试消息已发送至 ${result.sent} 个目标`)
  })
}

async function refreshTelegram() {
  const data = await api<{ telegram_status: NonNullable<typeof telegramStatus.value> }>('admin/settings')
  telegramStatus.value = data.telegram_status
}

async function loadSettings() {
  const data = await api<{
    settings: Settings
    api_key_configured: boolean
    agent_listener: { address: string; mode: string } | null
    telegram_status: { state: string; username?: string; error?: string }
  }>('admin/settings')
  Object.assign(form, data.settings)
  proxyTrustText.value = (form.proxy_trusted_cidrs || []).join('\n')
  targetDenyText.value = (form.target_deny_cidrs || []).join('\n')
  hasKey.value = data.api_key_configured
  listener.value = data.agent_listener
  telegramAdmins.value = (form.telegram.admin_ids || []).join('\n')
  telegramChats.value = (form.telegram.notification_chat_ids || []).join('\n')
  telegramStatus.value = data.telegram_status
}

const { loading, error, busy, run } = usePage(async () => {
  await loadSettings()
  await pollPanelUpdate()
})

// Nodes connect through the panel URL; the direct endpoint stays optional.
function currentAddress() {
  form.panel_url = location.origin
}

async function save() {
  await run(async () => {
    await api('admin/settings', 'PUT', {
      ...form,
      telegram: { ...form.telegram, admin_ids: telegramIDs(telegramAdmins.value, true), notification_chat_ids: telegramIDs(telegramChats.value, false) },
      proxy_trusted_cidrs: cidrs(proxyTrustText.value),
      target_deny_cidrs: cidrs(targetDenyText.value),
    })
    await loadSettings()
    await loadSite()
    ElMessage.success('系统设置已保存')
  })
}

async function key() {
  try {
    if (hasKey.value) {
      await ElMessageBox.confirm('生成或设置新密钥会使旧管理 API 密钥失效。', '更新管理密钥', { confirmButtonText: '更新', cancelButtonText: '取消' })
    }
    await run(async () => {
      const data = await api<{ key: string }>('admin/settings/api-key', 'POST', { key: customKey.value })
      shownKey.value = data.key
      customKey.value = ''
      hasKey.value = true
      keyDialog.value = true
    })
  } catch {
    /* cancelled */
  }
}

async function revoke() {
  try {
    await ElMessageBox.confirm('撤销后，现有管理 API 密钥将不能调用后台接口。', '撤销管理密钥', { confirmButtonText: '撤销', cancelButtonText: '取消' })
  } catch {
    return
  }
  await run(async () => {
    await api('admin/settings/api-key', 'DELETE', {})
    hasKey.value = false
    ElMessage.success('管理 API 密钥已撤销')
  })
}

async function copyKey() {
  try {
    await copyText(shownKey.value)
    ElMessage.success('密钥已复制')
  } catch {
    ElMessage.warning('复制失败，请手动选择复制')
  }
}
</script>
<template>
  <PageContent :loading="loading" :error="error">
    <PageHeader title="系统设置" description="站点、注册、通知、安全与更新策略">
      <template #actions>
        <el-button type="primary" :loading="busy" @click="save">保存设置</el-button>
      </template>
    </PageHeader>

    <section class="surface">
      <el-tabs v-model="activeTab" class="settings-tabs">
        <el-tab-pane label="站点与连接" name="site">
          <div class="section-body settings-form">
            <el-form label-position="top" @submit.prevent="save">
              <div class="form-section-title">站点与连接地址</div>
              <el-form-item label="站点名称">
                <el-input v-model="form.site_name" maxlength="64" />
              </el-form-item>
              <el-form-item label="系统版权编号">
                <el-input v-model="form.copyright_number" maxlength="64" placeholder="可选，填写后显示在页脚" />
              </el-form-item>
              <el-form-item label="面板对外地址">
                <el-input v-model="form.panel_url" placeholder="https://panel.example.com" />
                <el-button class="settings-inline-action" @click="currentAddress">填入当前面板地址</el-button>
                <span class="field-tip panel-url-tip">节点通过此地址连接面板并下载安装文件，须为节点可以访问的 HTTPS 地址，可经过 Nginx 和 CDN。反向代理需放行 WebSocket。</span>
              </el-form-item>
              <div class="form-section-title">节点直连地址（可选，用于加速上报）</div>
              <p class="field-tip direct-endpoint-tip">留空时节点只通过面板地址连接。直连端口不经过反向代理和 CDN，上报更快，但须每个节点都能访问。填写后，节点先探测直连地址，能连通才切换；连不通的节点继续使用面板地址。</p>
              <div class="form-grid">
                <el-form-item label="直连域名 / IP">
                  <el-input v-model="form.agent_host" placeholder="留空则只用面板地址" clearable />
                </el-form-item>
                <el-form-item label="直连端口">
                  <el-input-number v-model="form.agent_port" :min="1" :max="65535" />
                </el-form-item>
              </div>
              <el-form-item label="直连方式">
                <el-select v-model="form.agent_transport">
                  <el-option label="HTTPS（公共证书 / Nginx 代理）" value="tls" />
                  <el-option label="HTTP（明文 HTTP/2）" value="plain" />
                </el-select>
                <span class="field-tip">保存后立即切换控制端口的连接方式，无需重启。HTTP 会关闭控制端口 TLS：节点密钥和终端会话请求以明文经过网络，只适合内网或测试；公网请用 HTTPS 或只用面板地址。HTTPS 使用已配置的证书，或已有 Nginx TLS 代理。</span>
              </el-form-item>
              <p class="field-tip">控制端口始终保持监听：清空直连地址后，支持面板地址的节点自动改用面板地址，旧版本节点继续使用已保存的直连地址，不会断开。HTTP 直连需放行控制端口。</p>
              <p v-if="listener" class="field-tip">当前控制监听：{{ listener.address }} · {{ listener.mode === 'tls' ? 'TLS' : listener.mode === 'proxy' ? 'Nginx TLS 代理后端' : 'HTTP' }}</p>
            </el-form>
          </div>
        </el-tab-pane>

        <el-tab-pane label="用户注册" name="registration">
          <div class="section-body settings-form">
            <el-form label-position="top" @submit.prevent="save">
              <div class="form-section-title">用户注册</div>
              <el-form-item label="开放注册">
                <el-switch v-model="form.registration_enabled" />
                <span class="field-tip">关闭后仅管理员可以创建用户。</span>
              </el-form-item>
              <el-form-item label="注册邮件验证">
                <el-switch v-model="form.registration_email_verification" />
                <span class="field-tip">开启时须配置 SMTP 并验证邮箱；关闭后注册无需邮件验证码，人机验证仍按注册设置执行。</span>
              </el-form-item>
              <el-form-item label="强制邀请注册">
                <el-switch v-model="form.force_invite" :disabled="!form.referral_enabled" />
                <span class="field-tip">须先开启邀请返利。开启后必须填写有效的老用户邀请码。</span>
              </el-form-item>
              <el-form-item label="用户条款 URL">
                <el-input v-model="form.terms_url" placeholder="https://example.com/terms" />
              </el-form-item>
              <el-form-item label="隐私条款 URL">
                <el-input v-model="form.privacy_url" placeholder="https://example.com/privacy" />
              </el-form-item>
              <el-form-item label="人机验证方式">
                <el-select v-model="form.captcha_mode">
                  <el-option label="关闭" value="off" />
                  <el-option label="图形验证码" value="image" />
                </el-select>
                <span class="field-tip">注册与创建工单共用此设置。</span>
              </el-form-item>
            </el-form>
          </div>
        </el-tab-pane>

        <el-tab-pane label="邮件服务" name="mail">
          <div class="section-body settings-form">
            <el-form label-position="top" @submit.prevent="save">
              <div class="form-section-title">SMTP 邮件服务</div>
              <div class="form-grid">
                <el-form-item label="SMTP 主机">
                  <el-input v-model="form.smtp.host" placeholder="smtp.example.com" />
                </el-form-item>
                <el-form-item label="SMTP 端口">
                  <el-input-number v-model="form.smtp.port" :min="1" :max="65535" />
                </el-form-item>
                <el-form-item label="SMTP 连接方式">
                  <el-select v-model="form.smtp.security">
                    <el-option label="STARTTLS（通常 587）" value="starttls" />
                    <el-option label="TLS（通常 465）" value="tls" />
                    <el-option label="明文（本机 / 无认证中继）" value="plain" />
                  </el-select>
                </el-form-item>
                <el-form-item label="SMTP 用户名">
                  <el-input v-model="form.smtp.username" autocomplete="off" />
                </el-form-item>
                <el-form-item label="SMTP 密码 / 授权码">
                  <el-input v-model="form.smtp.password" type="password" show-password autocomplete="new-password" />
                </el-form-item>
                <el-form-item label="发件邮箱">
                  <el-input v-model="form.smtp.from" type="email" />
                </el-form-item>
                <el-form-item label="发件名称">
                  <el-input v-model="form.smtp.from_name" />
                </el-form-item>
              </div>
            </el-form>
          </div>
        </el-tab-pane>
<el-tab-pane label="邀请返利" name="referral">
          <div class="section-body settings-form">
            <el-form label-position="top" @submit.prevent="save">
              <div class="form-section-title">邀请返利</div>
              <el-form-item label="启用邀请返利">
                <el-switch v-model="form.referral_enabled" />
              </el-form-item>
              <div class="form-grid">
                <el-form-item label="默认返利类型">
                  <el-select v-model="form.referral_mode">
                    <el-option label="首次返利" value="first" />
                    <el-option label="循环返利" value="recurring" />
                  </el-select>
                </el-form-item>
                <el-form-item label="默认返利比例">
                  <el-input v-model="form.referral_rate" inputmode="decimal">
                    <template #append>%</template>
                  </el-input>
                </el-form-item>
              </div>
              <p class="field-tip">仅大于 0 元的套餐购买和续费参与返利，充值及免费套餐不计算。个人设置在用户管理中调整。</p>
            </el-form>
          </div>
        </el-tab-pane>

        <el-tab-pane label="Telegram" name="telegram">
          <div class="section-body settings-form">
            <el-form label-position="top" @submit.prevent="save">
              <div class="form-section-title">Telegram Bot</div>
              <el-form-item label="启用 Telegram Bot">
                <el-switch v-model="form.telegram.enabled" />
                <span class="field-tip">保存后生效。关闭时保留配置，停止机器人查询和自动通知。</span>
              </el-form-item>
              <el-form-item label="Bot 密钥">
                <el-input v-model="form.telegram.token" type="password" show-password autocomplete="new-password" placeholder="BotFather 提供的 Bot Token" />
                <span class="field-tip">开启 Bot 前填写密钥；关闭开关即可停止机器人。</span>
              </el-form-item>
              <el-form-item label="管理员 Telegram 用户 ID">
                <el-input v-model="telegramAdmins" type="textarea" :rows="3" placeholder="每行一个数字用户 ID" />
                <span class="field-tip">仅这些账号的私聊可以查询面板和节点。先私聊机器人发送 /start，可在权限提示中看到自己的用户 ID。</span>
              </el-form-item>
              <el-form-item label="IP / DDNS 通知目标 Chat ID">
                <el-input v-model="telegramChats" type="textarea" :rows="3" placeholder="每行一个 ID：用户私聊为正数，群组通常为负数" />
                <span class="field-tip">私聊接收人先发送 /start；群组先加入机器人。通知接收人不自动获得管理权限，群聊仅接收通知。</span>
              </el-form-item>
              <el-form-item label="近期 IP 更换统计周期">
                <el-input-number v-model="form.telegram.statistics_days" :min="1" :max="90" />
                <span class="field-tip">天；默认统计近 7 天，首次发现地址不计为更换。</span>
              </el-form-item>
              <p v-if="telegramStatus" class="field-tip">机器人状态：{{ telegramStates[telegramStatus.state] || telegramStatus.state }} <span v-if="telegramStatus.username">· @{{ telegramStatus.username }}</span> {{ telegramStatus.error || '' }}</p>
              <el-button :loading="busy" @click="run(refreshTelegram)">刷新机器人状态</el-button>
              <el-button :loading="busy" :disabled="!form.telegram.token.trim() || !telegramChats.trim()" @click="sendTelegramTest">发送测试消息</el-button>
              <p class="field-tip">使用当前填写的密钥和通知目标，无需先保存或启用 Bot。测试消息只包含 Chat ID、聊天类型和测试时间。</p>
              <div v-if="telegramTest" class="field-tip">
                <p v-for="result in telegramTest.results" :key="result.chat_id">{{ result.chat_id }}{{ result.current_chat_id && result.current_chat_id !== result.chat_id ? ' → ' + result.current_chat_id : '' }} · {{ result.sent ? '发送成功' : result.error }}</p>
              </div>
            </el-form>
          </div>
        </el-tab-pane>

        <el-tab-pane label="安全与 API" name="security">
          <div class="section-body settings-form">
            <el-form label-position="top" @submit.prevent="save">
              <div class="form-section-title">转发安全</div>
              <el-form-item label="PROXY Protocol 信任来源">
                <el-input v-model="proxyTrustText" type="textarea" :rows="4" placeholder="每行一个 CIDR，例如 192.0.2.10/32" />
                <span class="field-tip">只信任这些来源提供的客户端 IP；留空禁止规则接收 PROXY Protocol。仅管理员可以修改。</span>
              </el-form-item>
              <el-form-item label="PROXY Protocol 使用兼容 nyanpass 的行为">
                <div>
                  <el-switch v-model="form.proxy_nyanpass_compat" aria-describedby="proxy-nyanpass-compat-note" />
                  <div id="proxy-nyanpass-compat-note" class="field-tip">如果你使用 PROXY Protocol 的时候一切正常就请不要开启此选项</div>
                </div>
              </el-form-item>
              <el-form-item label="禁止转发的目标 IP 网段">
                <el-input v-model="targetDenyText" type="textarea" :rows="10" placeholder="每行一个 IPv4 / IPv6 CIDR" />
                <span class="field-tip">直转和隧道出口均检查实际解析后的 IP。默认禁止本机、内网、链路本地、组播、云 metadata 等特殊地址；需要内网转发时移除对应网段，留空允许全部目标。旧节点须升级后才能执行这些限制。</span>
              </el-form-item>
            </el-form>
            <div class="form-section-title api-key-section">管理 API 密钥</div>
            <p class="subtle">{{ hasKey ? '已配置管理 API 密钥。原值不会再次显示。' : '尚未配置管理 API 密钥。' }}此密钥用于自动化管理接口，不是节点密钥，也不会包含在节点安装命令中。</p>
            <el-input v-model="customKey" type="password" show-password autocomplete="new-password" placeholder="可填写 32–256 字符自定义密钥，留空自动生成" />
            <div class="admin-actions settings-key-actions">
              <el-button :loading="busy" @click="key">{{ hasKey ? '更新管理 API 密钥' : '生成管理 API 密钥' }}</el-button>
              <el-button v-if="hasKey" type="danger" plain :loading="busy" @click="revoke">撤销密钥</el-button>
            </div>
          </div>
        </el-tab-pane>

        <el-tab-pane label="节点安装" name="installation">
          <div class="section-body settings-form">
            <el-form label-position="top" @submit.prevent="save">
              <div class="form-section-title">节点一键安装</div>
              <p class="field-tip">节点安装和升级命令形如 <code>bash &lt;(curl -fsSL '面板地址/install.sh') …</code>，从面板地址下载本面板当前提交的安装脚本和节点程序，只需在「站点与连接」填写 HTTPS 面板地址。</p>
              <p class="field-tip">以下下载设置保持 auto 和 latest 即可：auto 使用面板提供的 HTTPS 下载地址，latest 跟随面板当前提交。</p>
              <el-form-item label="安装脚本地址">
                <el-input v-model="form.installer_url" placeholder="auto" />
              </el-form-item>
              <el-form-item label="Agent 版本下载根地址">
                <el-input v-model="form.release_base_url" placeholder="auto" />
              </el-form-item>
              <div class="form-grid">
                <el-form-item label="Agent 版本">
                  <el-input v-model="form.agent_version" placeholder="latest" />
                </el-form-item>
              </div>
            </el-form>
          </div>
        </el-tab-pane>

        <el-tab-pane label="软件更新" name="updates">
          <div class="section-body settings-form">
            <div class="form-section-title">软件更新</div>
            <p class="field-tip">
              更新来源 <a :href="versionManifestURL" target="_blank" rel="noopener">ny333.fluxapi.pro/version.json</a>
              <span v-if="panelStatus"> · 当前提交 <code :title="panelStatus.current_version">{{ shortVersion(panelStatus.current_version) }}</code></span>
            </p>
            <div class="admin-actions">
              <el-button :loading="checkingUpdate" @click="checkUpdate">检查更新</el-button>
              <el-button
                type="primary"
                :loading="submittingUpdate || updating"
                :disabled="!panelStatus?.supported || updating || updateInfo?.update_available === false"
                @click="updatePanel"
              >立即更新</el-button>
            </div>
            <p v-if="panelStatus?.task" class="field-tip">{{ updateText[panelStatus.task.state] || panelStatus.task.state }} · <code :title="panelStatus.task.version">{{ shortVersion(panelStatus.task.version) }}</code> {{ panelStatus.task.error || '' }}</p>
            <p v-if="panelStatus && !panelStatus.supported" class="field-tip">请在面板服务器执行 update-from-source.sh 以安装网页更新服务。</p>
            <p v-if="updateInfo" class="field-tip">已发布版本 <a :href="updateInfo.latest.url" :title="updateInfo.latest.version" target="_blank" rel="noopener">{{ shortVersion(updateInfo.latest.version) }}</a> · {{ updateInfo.update_available ? '有可用更新' : '已是最新版本' }}</p>
            <p class="field-tip">部署成功后，已接入源码更新的启用节点会收到同一提交。离线节点将在重新连接时更新。</p>
          </div>
        </el-tab-pane>
      </el-tabs>

      <div class="settings-footer">
        <el-button type="primary" :loading="busy" @click="save">保存设置</el-button>
        <span class="field-tip">保存所有栏目中的修改</span>
      </div>
    </section>

    <el-dialog v-model="keyDialog" title="保存管理 API 密钥" width="600px" @closed="shownKey = ''">
      <p>只显示这一次，请保存到自己的密钥管理工具中。</p>
      <el-input :model-value="shownKey" type="textarea" :rows="3" readonly />
      <template #footer>
        <el-button type="primary" @click="copyKey">复制密钥</el-button>
      </template>
    </el-dialog>
  </PageContent>
</template>

<style scoped>
.settings-tabs :deep(.el-tabs__header) {
  margin: 0;
  padding: 12px 24px;
  border-bottom: 1px solid var(--border);
}
.settings-tabs :deep(.el-tabs__nav-wrap::after),
.settings-tabs :deep(.el-tabs__active-bar) { display: none; }
.settings-tabs :deep(.el-tabs__item) {
  height: 38px;
  padding: 0 16px !important;
  border-radius: 12px;
  font-weight: 500;
  transition: background-color .2s, color .2s;
}
.settings-tabs :deep(.el-tabs__item:hover),
.settings-tabs :deep(.el-tabs__item.is-active) {
  background: var(--el-color-primary-light-9);
  color: var(--el-color-primary);
}
.settings-tabs :deep(.el-tabs__nav-prev),
.settings-tabs :deep(.el-tabs__nav-next) { line-height: 38px; }
.settings-footer {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 18px 24px;
  border-top: 1px solid var(--border);
}
.settings-footer .field-tip { margin: 0; }
.panel-url-tip { flex-basis: 100%; }
@media (max-width: 600px) {
  .settings-tabs :deep(.el-tabs__header) { padding: 10px 14px; }
  .settings-tabs :deep(.el-tabs__item) { padding: 0 13px !important; }
  .settings-form, .settings-footer { padding: 18px 16px; }
}
</style>
