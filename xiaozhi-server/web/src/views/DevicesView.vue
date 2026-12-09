<script setup>
import { state } from '../store'
</script>

<template>
  <div>
    <div class="card panel">
      <h2>在线设备 <span class="tag">{{ state.deviceCount }} 台</span></h2>
      <table>
        <thead><tr><th>会话 ID</th><th>设备 ID</th><th>状态</th><th>上行帧</th><th>下行帧</th><th>在线时长</th></tr></thead>
        <tbody>
          <tr v-for="d in state.devices" :key="d.session_id">
            <td><code>{{ d.session_id }}</code></td>
            <td>{{ d.device_id || '—' }}</td>
            <td><span class="pill" :class="d.state === 'idle' ? 'off' : 'on'">{{ d.state }}</span></td>
            <td>{{ d.frames_up }}</td>
            <td>{{ d.frames_down }}</td>
            <td>{{ d.duration_sec }}s</td>
          </tr>
        </tbody>
      </table>
      <div v-if="!state.devices.length" class="empty">
        <div class="big">▣</div>暂无设备连接<br /><span class="sub">运行 test/keep_device_online.py 模拟一台设备后这里会实时显示</span>
      </div>
    </div>
    <div class="card panel">
      <h2>设备接入方式</h2>
      <div class="note">
        1. 长按设备进配网模式 → 连 <b>Xiaozhi-</b> 热点<br />
        2. 浏览器打开配网页 → 高级选项 → 填 OTA 地址<br />
        3. 保存重启 → 设备开机自动报到，拿到 WS 地址后连上后台<br />
        <b>全程不重烧固件</b>（M3 音乐播放才需重烧专用固件）。WiFi 需 2.4GHz。
      </div>
    </div>
  </div>
</template>
