<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { state, refresh } from './store'
import OverviewView from './views/OverviewView.vue'
import AgentsView from './views/AgentsView.vue'
import DevicesView from './views/DevicesView.vue'
import CapabilitiesView from './views/CapabilitiesView.vue'
import LLMConfigView from './views/LLMConfigView.vue'
import ToolsView from './views/ToolsView.vue'
import HistoryView from './views/HistoryView.vue'
import PerformanceView from './views/PerformanceView.vue'
import LLMLogsView from './views/LLMLogsView.vue'
import MusicHubView from './views/MusicHubView.vue'
import WeatherView from './views/WeatherView.vue'
import NewsView from './views/NewsView.vue'
import TTSView from './views/TTSView.vue'
import ConfigView from './views/ConfigView.vue'
import DiagView from './views/DiagView.vue'
import LogsView from './views/LogsView.vue'
import TextChatView from './views/TextChatView.vue'

const nav = [
  { key: 'overview', label: '总览', icon: '◫', comp: OverviewView },
  { key: 'agents', label: '智能体管理', icon: '✦', comp: AgentsView },
  { key: 'devices', label: '设备', icon: '▣', comp: DevicesView },
  { key: 'capabilities', label: '能力配置', icon: '◇', comp: CapabilitiesView },
  { key: 'llm', label: 'LLM 配置', icon: '◈', comp: LLMConfigView },
  { key: 'tools', label: '工具', icon: '⚒', comp: ToolsView },
  { key: 'history', label: '对话记录', icon: '◷', comp: HistoryView },
  { key: 'performance', label: '性能分析', icon: '◫', comp: PerformanceView },
  { key: 'llmlogs', label: 'LLM 调用日志', icon: '⌁', comp: LLMLogsView },
  { key: 'music', label: '音源与音乐', icon: '♫', comp: MusicHubView },
  { key: 'weather', label: '天气与报时', icon: '☼', comp: WeatherView },
  { key: 'news', label: '新闻资讯', icon: '▤', comp: NewsView },
  { key: 'tts', label: '语音合成', icon: '◖', comp: TTSView },
  { key: 'config', label: '系统配置', icon: '⚙', comp: ConfigView },
  { key: 'diag', label: '链路诊断', icon: '◎', comp: DiagView },
  { key: 'textchat', label: '文字调试台', icon: '⌨', comp: TextChatView },
  { key: 'logs', label: '运行日志', icon: '▤', comp: LogsView },
]

const validKeys = nav.map((n) => n.key)

// 从 URL hash 解析当前页，非法值回退到 overview
function pageFromHash() {
  const m = location.hash.match(/^#\/?([A-Za-z0-9_-]+)/)
  let key = m && m[1]
  // 兼容旧书签：原「自定义源管理」已并入「音源与音乐」
  if (key === 'musicsources') key = 'music'
  return validKeys.includes(key) ? key : 'overview'
}

const current = ref(pageFromHash())
const currentComp = computed(() => nav.find((n) => n.key === current.value)?.comp)
const currentLabel = computed(() => nav.find((n) => n.key === current.value)?.label || '')
const devBadge = computed(() => state.overview?.online_devices ?? 0)
const toolBadge = computed(() => state.overview?.tool_count ?? 0)

function select(key) {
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
        <template v-for="(n, i) in nav" :key="n.key">
          <div v-if="n.key === 'config'" class="sec">诊断</div>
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
          <button class="logout" type="button" @click="logout">退出登录</button>
        </div>
      </header>
      <div class="content">
        <component :is="currentComp" class="page" />
      </div>
    </div>
  </div>
</template>
