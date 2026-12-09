<script setup>
import { computed } from 'vue'
import { state } from '../store'

const pretty = computed(() => JSON.stringify(state.config || {}, null, 2))
</script>

<template>
  <div class="card panel">
    <h2>当前配置 <span class="tag">脱敏展示</span></h2>
    <div class="code">{{ pretty }}</div>
    <div class="note">API Key 仅展示环境变量名，不暴露明文。修改请编辑 <b>configs/config.yaml</b> 后重启服务。</div>
  </div>
</template>
