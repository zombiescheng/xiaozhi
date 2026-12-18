<script setup>
import { onMounted, onUnmounted, ref } from 'vue'
import { state } from '../store'
import { api } from '../api'

const activation = ref({ enabled: false, message: '', devices: [] })
const code = ref('')
const binding = ref(false)
const msg = ref('')
let timer = null

async function loadActivation() {
  try {
    activation.value = await api.activation()
  } catch (e) {
    // 静默：顶部连接状态会提示
  }
}

async function toggleEnabled() {
  const next = !activation.value.enabled
  try {
    const r = await api.activationSetEnabled(next)
    if (r.ok) {
      activation.value.enabled = next
      msg.value = next ? '已开启设备绑定：未绑定设备开机将播报验证码' : '已关闭设备绑定：所有设备免绑定直连'
    }
  } catch (e) {
    msg.value = '切换失败：' + e.message
  }
}

async function bind() {
  const v = code.value.trim()
  if (!v) return
  binding.value = true
  msg.value = ''
  try {
    const r = await api.activationBind(v)
    if (r.ok) {
      msg.value = '绑定成功：' + r.device_id
      code.value = ''
      await loadActivation()
    } else {
      msg.value = '绑定失败：' + (r.error || '未知错误')
    }
  } catch (e) {
    msg.value = '绑定失败：' + e.message
  } finally {
    binding.value = false
  }
}

async function unbind(d) {
  if (!confirm('确认解绑 ' + d.device_id + '？设备下次开机会重新播报验证码。')) return
  try {
    const r = await api.activationUnbind(d.device_id)
    msg.value = r.ok ? '已解绑：' + d.device_id : '解绑失败：' + (r.error || '')
    await loadActivation()
  } catch (e) {
    msg.value = '解绑失败：' + e.message
  }
}

async function regenerate(d) {
  try {
    const r = await api.activationRegenerate(d.device_id)
    msg.value = r.ok ? ('已生成新验证码：' + r.code) : '生成失败：' + (r.error || '')
    await loadActivation()
  } catch (e) {
    msg.value = '生成失败：' + e.message
  }
}

onMounted(() => {
  loadActivation()
  timer = setInterval(loadActivation, 4000)
})
onUnmounted(() => clearInterval(timer))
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
      <h2>
        设备绑定（验证码自报）
        <span class="tag" :style="activation.enabled ? '' : 'background:#f1f3f7;color:#9ca3af'">
          {{ activation.enabled ? '已开启' : '已关闭' }}
        </span>
      </h2>

      <div class="switch-row">
        <div>
          <div style="font-size:13px;font-weight:600">要求设备绑定后才能接入</div>
          <div class="note" style="margin-top:2px">
            开启后：未绑定设备开机播报 6 位验证码，在此输入完成绑定；关闭时所有设备免绑定直连（默认）。
          </div>
        </div>
        <button class="btn" :class="activation.enabled ? 'danger' : 'primary'" @click="toggleEnabled">
          {{ activation.enabled ? '关闭绑定' : '开启绑定' }}
        </button>
      </div>

      <div class="bind-box">
        <div class="bind-input-row">
          <input
            v-model="code"
            class="input code-input"
            maxlength="6"
            inputmode="numeric"
            placeholder="输入设备播报的 6 位验证码"
            @keyup.enter="bind"
          />
          <button class="btn primary" :disabled="binding || code.trim().length !== 6" @click="bind">
            {{ binding ? '绑定中…' : '确认绑定' }}
          </button>
        </div>
        <div v-if="msg" class="note" style="color:var(--brand)">{{ msg }}</div>
      </div>

      <div v-if="activation.devices && activation.devices.length">
        <h3 style="font-size:12px;margin:18px 0 8px;color:var(--muted)">设备列表</h3>
        <table>
          <thead>
            <tr><th>设备 ID (MAC)</th><th>状态</th><th>验证码</th><th>板型 / 固件</th><th>最近报到</th><th>操作</th></tr>
          </thead>
          <tbody>
            <tr v-for="d in activation.devices" :key="d.device_id">
              <td><code>{{ d.device_id }}</code></td>
              <td>
                <span class="pill" :class="d.status === 'bound' ? 'on' : (d.code_expired ? 'warn' : 'off')">
                  {{ d.status === 'bound' ? '已绑定' : (d.code_expired ? '验证码过期' : '待绑定') }}
                </span>
              </td>
              <td>
                <b v-if="d.status === 'pending'" class="code-text">{{ d.code }}</b>
                <span v-else>—</span>
              </td>
              <td>{{ [d.board, d.app_version].filter(Boolean).join(' / ') || '—' }}</td>
              <td>{{ d.last_seen ? d.last_seen.replace('T', ' ').slice(0, 19) : '—' }}</td>
              <td class="op-cell">
                <template v-if="d.status === 'bound'">
                  <button class="btn-mini danger" @click="unbind(d)">解绑</button>
                </template>
                <template v-else>
                  <button class="btn-mini ghost" @click="regenerate(d)">换码</button>
                </template>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <div v-else class="empty" style="padding:20px">
        <div class="big">◌</div>暂无报到设备<br /><span class="sub">开启绑定后，让设备开机报到即可在此看到验证码</span>
      </div>
    </div>

    <div class="card panel">
      <h2>设备接入方式</h2>
      <div class="note">
        1. 长按设备进配网模式 → 连 <b>Xiaozhi-</b> 热点<br />
        2. 浏览器打开配网页 → 高级选项 → 填 OTA 地址<br />
        3. 保存重启 → 设备开机自动报到，拿到 WS 地址后连上后台<br />
        <b>全程不重烧固件</b>（M3 音乐播放才需重烧专用固件）。WiFi 需 2.4GHz。<br />
        <b>开启绑定时</b>：设备报到后屏幕显示并语音播报 6 位验证码，在上方输入即完成绑定；验证码 10 分钟有效，过期可点「换码」。
      </div>
    </div>
  </div>
</template>

<style scoped>
.switch-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 12px 14px;
  background: var(--card);
  border: 1px solid var(--line);
  border-radius: 10px;
}
.bind-box {
  margin-top: 14px;
  padding: 14px;
  border: 1px dashed var(--line);
  border-radius: 10px;
}
.bind-input-row { display: flex; gap: 10px; }
.code-input {
  flex: 1;
  font-size: 18px;
  letter-spacing: 6px;
  font-weight: 700;
  text-align: center;
}
.code-text {
  font-size: 18px;
  letter-spacing: 3px;
  color: var(--brand);
  font-variant-numeric: tabular-nums;
}
.op-cell { white-space: nowrap; }
</style>
