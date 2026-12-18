<script setup>
import { ref } from 'vue'
import LogsView from './LogsView.vue'
import LLMLogsView from './LLMLogsView.vue'
import MusicCallsView from './MusicCallsView.vue'

// 系统日志：运行日志（默认）/ LLM 调用日志 / 歌曲调用日志
const tab = ref('logs')
const tabs = [
  { key: 'logs', label: '运行日志' },
  { key: 'llm', label: 'LLM 调用日志' },
  { key: 'music', label: '歌曲调用日志' },
]
</script>

<template>
  <div class="syslogs">
    <div class="tabs">
      <div
        v-for="t in tabs"
        :key="t.key"
        class="tab"
        :class="{ active: tab === t.key }"
        @click="tab = t.key"
      >{{ t.label }}</div>
    </div>
    <LogsView v-if="tab === 'logs'" />
    <LLMLogsView v-else-if="tab === 'llm'" />
    <MusicCallsView v-else />
  </div>
</template>

<style scoped>
.tabs { display: flex; gap: 4px; border-bottom: 1px solid var(--line); margin-bottom: 16px; flex-wrap: wrap; }
.tab { padding: 9px 15px; font-size: 13.5px; color: var(--muted); cursor: pointer; border-bottom: 2px solid transparent; font-weight: 600; }
.tab:hover { color: var(--ink); }
.tab.active { color: var(--brand); border-bottom-color: var(--brand); }
</style>
