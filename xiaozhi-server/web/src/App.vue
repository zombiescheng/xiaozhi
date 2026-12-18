<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { state, refresh } from './store'
import { api } from './api'
import OverviewView from './views/OverviewView.vue'
import AgentsView from './views/AgentsView.vue'
import DevicesView from './views/DevicesView.vue'
import LLMConfigView from './views/LLMConfigView.vue'
import ToolsView from './views/ToolsView.vue'
import HistoryView from './views/HistoryView.vue'
import LLMLogsView from './views/LLMLogsView.vue'
import MusicHubView from './views/MusicHubView.vue'
import WeatherView from './views/WeatherView.vue'
import NewsView from './views/NewsView.vue'
import TTSView from './views/TTSView.vue'
import LogsView from './views/LogsView.vue'
import TextChatView from './views/TextChatView.vue'

const nav = [
  { key: 'overview', label: '总览', icon: '◫', comp: OverviewView, adminOnly: true },
  { key: 'agents', label: '智能体管理', icon: '✦', comp: AgentsView },
  { key: 'devices', label: '设备', icon: '▣', comp: DevicesView },
  { key: 'llm', label: 'LLM 配置', icon: '◈', comp: LLMConfigView },
  { key: 'tools', label: '工具', icon: '⚒', comp: ToolsView },
  { key: 'history', label: '对话记录', icon: '◷', comp: HistoryView },
  { key: 'llmlogs', label: 'LLM 调用日志', icon: '⌁', comp: LLMLogsView },
  { key: 'music', label: '音源与音乐', icon: '♫', comp: MusicHubView },
  { key: 'weather', label: '天气与报时', icon: '☼', comp: WeatherView },
  { key: 'news', label: '新闻资讯', icon: '▤', comp: NewsView },
  { key: 'tts', label: '语音合成', icon: '◖', comp: TTSView },
  { key: 'textchat', label: '文字调试台', icon: '⌨', comp: TextChatView },
  { key: 'logs', label: '运行日志', icon: '▤', comp: LogsView },
]

// 管理员标记由 /account/profile 回填；总览（含性能分析）仅管理员可见。
const isAdmin = ref(false)
const visibleNav = computed(() => nav.filter((n) => !n.adminOnly || isAdmin.value))
function allowedKeys() {
  return visibleNav.value.map((n) => n.key)
}

// 从 URL hash 解析当前页；普通账号访问 #/overview 会回退到智能体管理。
function pageFromHash() {
  const m = location.hash.match(/^#\/?([A-Za-z0-9_-]+)/)
  let key = m && m[1]
  // 兼容旧书签：原「自定义源管理」已并入「音源与音乐」
  if (key === 'musicsources') key = 'music'
  return allowedKeys().includes(key) ? key : (isAdmin.value ? 'overview' : 'agents')
}

const current = ref(pageFromHash())
const currentComp = computed(() => visibleNav.value.find((n) => n.key === current.value)?.comp)
const currentLabel = computed(() => visibleNav.value.find((n) => n.key === current.value)?.label || '')
const devBadge = computed(() => state.devices?.length ?? 0)
const toolBadge = computed(() => state.tools?.length ?? 0)

function select(key) {
  if (key === 'overview' && !isAdmin.value) key = 'agents'
  // pushState 写入 hash：刷新可保持，且支持浏览器前进/后退
  if (location.hash !== '#/' + key) history.pushState(null, '', '#/' + key)
  current.value = key
  refresh(key)
}

// 浏览器前进/后退、或页面内 <a href="#/llm"> 跳转时同步页面
function onPopState() {
  const key = pageFromHash()
  if (key !== current.value) {
    current.value = key
    refresh(key)
  }
}

async function logout() {
  try {
    await fetch('/api/admin/logout', { method: 'POST', credentials: 'same-origin' })
  } finally {
    location.assign('/login')
  }
}

// ---- 账号：当前用户名 + 修改密码 ----
const username = ref('')
const showPwd = ref(false)
const pwdOld = ref('')
const pwdNew = ref('')
const pwdConfirm = ref('')
const pwdMsg = ref('')
const pwdBusy = ref(false)

onMounted(async () => {
  try {
    const p = await api.profile()
    username.value = p.user?.username || ''
    isAdmin.value = !!p.user?.is_admin
    // 账号权限回填后重新校验当前页：普通账号不能停留在总览。
    const page = pageFromHash()
    if (page !== current.value) {
      current.value = page
      refresh(page)
    }
  } catch (e) { /* 忽略：401 时 api 已跳转登录 */ }
})

async function changePassword() {
  pwdMsg.value = ''
  if (pwdNew.value !== pwdConfirm.value) {
    pwdMsg.value = '两次输入的新密码不一致'
    return
  }
  if (pwdNew.value.length < 6) {
    pwdMsg.value = '新密码至少 6 位'
    return
  }
  pwdBusy.value = true
  try {
    await api.changePassword(pwdOld.value, pwdNew.value)
    showPwd.value = false
    pwdOld.value = pwdNew.value = pwdConfirm.value = ''
    alert('密码已修改')
  } catch (e) {
    pwdMsg.value = e.message || '修改失败'
  } finally {
    pwdBusy.value = false
  }
}

let timer = null
onMounted(() => {
  window.addEventListener('popstate', onPopState)
  window.addEventListener('hashchange', onPopState)
  refresh(current.value)
  timer = setInterval(() => refresh(current.value), 2000)
})
onUnmounted(() => {
  window.removeEventListener('popstate', onPopState)
  window.removeEventListener('hashchange', onPopState)
  clearInterval(timer)
})
</script>

<template>
  <div class="app">
    <aside class="side">
      <div class="brand">
        <div class="logo"><span>智</span>小智管理台</div>
        <div class="ver">Vue3 · 自建后台 M1/M2</div>
      </div>
      <nav class="nav">
        <template v-for="(n, i) in visibleNav" :key="n.key">
          <div v-if="n.key === 'textchat'" class="sec">诊断</div>
          <a
            :class="{ active: current === n.key, future: n.future }"
            @click="select(n.key)"
          >
            <span class="ic">{{ n.icon }}</span>{{ n.label }}
            <span v-if="n.key === 'devices'" class="badge">{{ devBadge }}</span>
            <span v-if="n.key === 'tools'" class="badge">{{ toolBadge }}</span>
            <span v-if="n.future" class="lock">M3</span>
          </a>
        </template>
      </nav>
      <div class="side-foot">数据实时读取自服务进程<br />自动刷新 · 2s</div>
    </aside>

    <div class="main">
      <header class="top">
        <h1>{{ currentLabel }}</h1>
        <div class="top-right">
          <div class="conn">
            <span class="dot" :class="state.connected ? 'on' : 'err'"></span>
            <span>{{ state.connected ? '服务在线 · 实时' : '服务未连接' }}</span>
          </div>
          <span class="whoami" v-if="username">{{ username }}<b class="role-tag" :class="isAdmin ? 'role-admin' : 'role-user'">{{ isAdmin ? '管理员' : '普通用户' }}</b></span>
          <button class="pwd-btn" type="button" @click="showPwd = true">修改密码</button>
          <button class="logout" type="button" @click="logout">退出登录</button>
        </div>
      </header>
      <div class="content">
        <component :is="currentComp" class="page" />
      </div>
    </div>

    <!-- 修改密码弹窗 -->
    <div v-if="showPwd" class="modal-mask" @click.self="showPwd = false">
      <div class="modal">
        <h2>修改密码</h2>
        <label>原密码</label>
        <input v-model="pwdOld" type="password" placeholder="请输入当前密码" />
        <label>新密码</label>
        <input v-model="pwdNew" type="password" placeholder="至少 6 位" />
        <label>确认新密码</label>
        <input v-model="pwdConfirm" type="password" placeholder="再次输入新密码" @keyup.enter="changePassword" />
        <p v-if="pwdMsg" class="modal-err">{{ pwdMsg }}</p>
        <div class="modal-actions">
          <button type="button" @click="showPwd = false">取消</button>
          <button type="button" class="primary" :disabled="pwdBusy" @click="changePassword">{{ pwdBusy ? '提交中...' : '确认修改' }}</button>
        </div>
      </div>
    </div>
  </div>
</template>
