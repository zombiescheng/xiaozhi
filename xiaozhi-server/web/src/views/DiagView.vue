<script setup>
function openDemo() {
  window.location.href = './live-demo.html'
}
</script>

<template>
  <div class="card panel">
    <h2>链路诊断</h2>
    <div class="note" style="margin-top:0">
      完整通信链路：<b>OTA 报到 → WS 握手 → listen 收音 → ASR 识别 → LLM → TTS → 音频下行</b>。<br />
      下面的演示页会模拟一台设备走完整个流程，并实时显示每一步的帧。
    </div>
    <div style="margin-top:16px">
      <button class="btn" @click="openDemo">打开实时通信演示 →</button>
    </div>
  </div>
</template>
