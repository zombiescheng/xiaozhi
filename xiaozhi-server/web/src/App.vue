<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { state, refresh } from './store'
import OverviewView from './views/OverviewView.vue'
import DevicesView from './views/DevicesView.vue'
import CapabilitiesView from './views/CapabilitiesView.vue'
import ToolsView from './views/ToolsView.vue'
import HistoryView from './views/HistoryView.vue'
import PerformanceView from './views/PerformanceView.vue'
import MusicView from './views/MusicView.vue'
import WeatherView from './views/WeatherView.vue'
import ConfigView from './views/ConfigView.vue'
import DiagView from './views/DiagView.vue'
import LogsView from './views/LogsView.vue'

const nav = [
  { key: 'overview', label: '总览', icon: '◫', comp: OverviewView },
  { key: 'devices', label: '设备', icon: '▣', comp: DevicesView },
  { key: 'capabilities', label: '能力配置', icon: '◇', comp: CapabilitiesView },
  { key: 'tools', label: '工具', icon: '⚒', comp: ToolsView },
  { key: 'history', label: '对话记录', icon: '◷', comp: HistoryView },
  { key: 'performance', label: '性能分析', icon: '◫', comp: PerformanceView },
  { key: 'music', label: '音源与音乐', icon: '♫', comp: MusicView },
  { key: 'weather', label: '天气与报时', icon: '☼', comp: WeatherView },
  { key: 'config', label: '系统配置', icon: '⚙', comp: ConfigView },
  { key: 'diag', label: '链路诊断', icon: '◎', comp: DiagView },
  { key: 'logs', label: '运行日志', icon: '▤', comp: LogsView },
]

const current = ref('overview')
const currentComp = computed(() => nav.find((n) => n.key === current.value)?.comp)
const currentLabel = computed(() => nav.find((n) => n.key === current.value)?.label || '')
const devBadge = computed(() => state.overview?.online_devices ?? 0)
const toolBadge = computed(() => state.overview?.tool_count ?? 0)

function select(key) {
  current.value = key
  refresh(key)
}

let timer = null
onMounted(() => {
  refresh(current.value)
  timer = setInterval(() => refresh(current.value), 2000)
})
onUnmounted(() => clearInterval(timer))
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
          <div v-if="i === 9" class="sec">诊断</div>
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
        <div class="conn">
          <span class="dot" :class="state.connected ? 'on' : 'err'"></span>
          <span>{{ state.connected ? '服务在线 · 实时' : '服务未连接' }}</span>
        </div>
      </header>
      <div class="content">
        <component :is="currentComp" class="page" />
      </div>
    </div>
  </div>
</template>
