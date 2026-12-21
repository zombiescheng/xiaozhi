<script setup>
import { computed } from 'vue'
import { state } from '../store'
import { fmtDur } from '../api'
import PerformanceView from './PerformanceView.vue'

const ov = computed(() => state.overview || {})
const started = computed(() => (ov.value.started_at || '').slice(11, 19))
</script>

<template>
  <div>
    <div class="cards">
      <div class="card stat"><div class="lab">在线设备</div><div class="val">{{ ov.online_devices ?? '—' }}</div><div class="foot">当前 WS 连接</div></div>
      <div class="card stat"><div class="lab">运行时长</div><div class="val">{{ fmtDur(ov.uptime_sec || 0) }}</div><div class="foot">启动于 {{ started }}</div></div>
      <div class="card stat"><div class="lab">已注册工具</div><div class="val">{{ ov.tool_count ?? '—' }}</div><div class="foot">MCP function_call</div></div>
    </div>

    <div class="card panel">
      <h2>服务地址</h2>
      <div class="kv"><span class="k">监听地址</span><span class="v">{{ ov.listen_addr || '—' }}</span></div>
      <div class="kv"><span class="k">下发 WS 地址</span><span class="v">{{ ov.ws_url || '—' }}</span></div>
      <div class="kv"><span class="k">OTA 路径</span><span class="v">{{ ov.ota_path || '—' }}</span></div>
      <div class="note">设备配网填 <b>http://&lt;局域网IP&gt;:8000/xiaozhi/ota/</b> 即可接入，无需重烧固件。设备会自报 6 位验证码，需先在「设备」页完成绑定后才能对话。</div>
    </div>

    <!-- 性能分析已从独立菜单合并到总览页 -->
    <PerformanceView />
  </div>
</template>
