<script setup>
import { computed } from 'vue'
import { state } from '../store'

function params(t) {
  return Object.keys((t.parameters && t.parameters.properties) || {}).join(', ') || '—'
}
const empty = computed(() => !state.tools.length)
</script>

<template>
  <div class="card panel">
    <h2>MCP 工具 <span class="tag">S3 插槽</span></h2>
    <table v-if="!empty">
      <thead><tr><th>工具名</th><th>描述</th><th>参数</th></tr></thead>
      <tbody>
        <tr v-for="t in state.tools" :key="t.name">
          <td><code>{{ t.name }}</code></td>
          <td>{{ t.description }}</td>
          <td><code>{{ params(t) }}</code></td>
        </tr>
      </tbody>
    </table>
    <div v-if="empty" class="empty">
      <div class="big">⚒</div>当前无已启用工具<br /><span class="sub">M3 将启用 music_play；知识库以后加 knowledge_query</span>
    </div>
  </div>
</template>
