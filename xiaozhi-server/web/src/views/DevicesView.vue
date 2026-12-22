<script setup>
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { api } from '../api'

const PAGE_SIZE = 10

const devices = ref([])
const loading = ref(true)
const listErr = ref('')
const keyword = ref('')
const statusFilter = ref('all')
const agentFilter = ref('all')
const page = ref(1)

// 智能体元数据（展示设备所属智能体）
const agentNames = ref({})
const defaultAgentId = ref('')
const defaultAgentName = ref('小智')
const deviceMap = ref({}) // device_id -> agent_id

// 弹窗：'' | bind | detail | unbind | delete | guide
const modal = ref('')
const targetId = ref('')
const targetDevice = computed(() => devices.value.find((d) => d.device_id === targetId.value) || null)

const codeDigits = ref(['', '', '', '', '', ''])
const codeInputs = ref([])
const bindCode = computed(() => codeDigits.value.join(''))
const bindReady = computed(() => /^\d{6}$/.test(bindCode.value))
const bindErr = ref('')
const binding = ref(false)
const actionBusy = ref(false)

// ===== 提示 =====
const toast = ref('')
const toastErr = ref(false)
let toastTimer = null
function showToast(text, err = false) {
  toast.value = text
  toastErr.value = err
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => { toast.value = '' }, 2400)
}

// ===== 数据加载 =====
async function loadDevices() {
  try {
    const r = await api.activation()
    devices.value = r.devices || []
    listErr.value = ''
  } catch (e) {
    if (!devices.value.length) listErr.value = '加载设备失败：' + e.message
  } finally {
    loading.value = false
  }
}

async function loadMeta() {
  try {
    const [ag, dm] = await Promise.all([api.agents('page=1&page_size=1'), api.agentDeviceMap()])
    if (ag && ag.ok !== false) {
      agentNames.value = ag.agent_names || {}
      defaultAgentId.value = ag.summary?.default_id || ''
      defaultAgentName.value = ag.summary?.default_name || '小智'
    }
    deviceMap.value = dm.map || {}
  } catch (e) {
    // 元数据加载失败时沿用上次结果（默认智能体名称有兜底）
  }
}

async function refreshAll() {
  await Promise.all([loadDevices(), loadMeta()])
}

// ===== 状态与归属 =====
function effectiveStatus(d) {
  if (d.status === 'bound') return 'bound'
  return d.code_expired ? 'expired' : 'pending'
}
function explicitAgentId(d) {
  return deviceMap.value[d.device_id] || ''
}
function agentLabel(d) {
  const id = explicitAgentId(d)
  if (id) return agentNames.value[id] || '其他智能体'
  return defaultAgentName.value
}
function isDefaultBinding(d) {
  const id = explicitAgentId(d)
  return !id || id === defaultAgentId.value
}
const agentOptions = computed(() => {
  const list = Object.entries(agentNames.value).map(([id, name]) => ({ id, name }))
  list.sort((a, b) => {
    if (a.id === defaultAgentId.value) return -1
    if (b.id === defaultAgentId.value) return 1
    return a.name.localeCompare(b.name, 'zh-Hans-CN')
  })
  return list
})

// ===== 统计 =====
const stats = computed(() => {
  const list = devices.value
  const bound = list.filter((d) => d.status === 'bound')
  return {
    total: list.length,
    bound: bound.length,
    pending: list.length - bound.length,
    assigned: bound.filter((d) => !!explicitAgentId(d)).length,
  }
})

// ===== 筛选与分页（前端）=====
const filtered = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return devices.value.filter((d) => {
    const st = effectiveStatus(d)
    if (statusFilter.value !== 'all' && st !== statusFilter.value) return false
    if (agentFilter.value !== 'all') {
      if (st !== 'bound') return false
      const aid = explicitAgentId(d) || defaultAgentId.value || '__default'
      if (aid !== agentFilter.value) return false
    }
    if (kw) {
      const hay = [d.device_id, d.client_id, d.board, d.app_version, d.ua].filter(Boolean).join(' ').toLowerCase()
      if (!hay.includes(kw)) return false
    }
    return true
  })
})
const total = computed(() => filtered.value.length)
const pages = computed(() => Math.max(1, Math.ceil(total.value / PAGE_SIZE)))
const pageSafe = computed(() => Math.min(page.value, pages.value))
const paged = computed(() => {
  const start = (pageSafe.value - 1) * PAGE_SIZE
  return filtered.value.slice(start, start + PAGE_SIZE)
})
watch([keyword, statusFilter, agentFilter], () => { page.value = 1 })

// ===== 时间格式 =====
function fmtAbs(ts) {
  if (!ts) return '—'
  const d = new Date(ts)
  if (isNaN(d.getTime())) return String(ts).replace('T', ' ').slice(0, 19)
  const p = (n) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}
function fmtShort(ts) {
  const s = fmtAbs(ts)
  return s === '—' ? '' : s.slice(5, 16)
}
function fmtRel(ts) {
  if (!ts) return '—'
  const t = new Date(ts).getTime()
  if (isNaN(t)) return '—'
  const diff = Math.max(0, Date.now() - t)
  const m = Math.floor(diff / 60000)
  if (m < 1) return '刚刚'
  if (m < 60) return m + ' 分钟前'
  const h = Math.floor(m / 60)
  if (h < 24) return h + ' 小时前'
  const day = Math.floor(h / 24)
  if (day < 30) return day + ' 天前'
  return fmtShort(ts)
}
function eventsOf(d) {
  if (d.virtual) return [{ label: '系统内置虚拟设备', at: d.created_at || d.bound_at }]
  const ev = []
  if (d.created_at) ev.push({ label: '首次报到', at: d.created_at })
  if (d.bound_at) ev.push({ label: '完成绑定（验证码 6 位）', at: d.bound_at })
  if (d.last_seen) ev.push({ label: '最近报到', at: d.last_seen })
  return ev.sort((a, b) => new Date(b.at).getTime() - new Date(a.at).getTime())
}

// ===== 弹窗 =====
function onKeydown(e) {
  if (e.key === 'Escape' && modal.value) closeModal()
}
function closeModal() {
  if (binding.value || actionBusy.value) return
  modal.value = ''
  targetId.value = ''
  resetBindCode()
}
function openBind() {
  resetBindCode()
  modal.value = 'bind'
  nextTick(() => focusCode(0))
}
function openDetail(d) { targetId.value = d.device_id; modal.value = 'detail' }
function openUnbind(d) { targetId.value = d.device_id; modal.value = 'unbind' }
function openDelete(d) { targetId.value = d.device_id; modal.value = 'delete' }

function resetBindCode() {
  codeDigits.value = ['', '', '', '', '', '']
  bindErr.value = ''
}
function setCodeRef(i, el) {
  if (el) codeInputs.value[i] = el
}
function focusCode(i) {
  const el = codeInputs.value[i]
  if (el) { el.focus(); if (el.select) el.select() }
}
// 把 digits 从第 start 位起依次填入 6 个方框，并移动焦点到下一个待输入格。
function fillDigits(start, digits) {
  const next = codeDigits.value.slice()
  let p = start
  for (const ch of digits) {
    if (p > 5) break
    next[p] = ch
    p++
  }
  codeDigits.value = next
  if (bindErr.value) bindErr.value = ''
  focusCode(p > 5 ? 5 : p)
}
function onCodeInput(i, ev) {
  const digits = (ev.target.value || '').replace(/\D/g, '')
  if (!digits) {
    const next = codeDigits.value.slice()
    next[i] = ''
    codeDigits.value = next
    ev.target.value = ''
    return
  }
  // 单格输入：从当前格写入；若浏览器一次写入多个字符（如输入法/自动填充），顺延填入后续格。
  fillDigits(i, digits)
}
function onCodeKeydown(i, ev) {
  if (ev.key === 'Backspace') {
    ev.preventDefault()
    const next = codeDigits.value.slice()
    if (next[i]) {
      next[i] = ''
      focusCode(i)
    } else if (i > 0) {
      next[i - 1] = ''
      focusCode(i - 1)
    }
    codeDigits.value = next
    if (bindErr.value) bindErr.value = ''
  } else if (ev.key === 'ArrowLeft' && i > 0) {
    ev.preventDefault()
    focusCode(i - 1)
  } else if (ev.key === 'ArrowRight' && i < 5) {
    ev.preventDefault()
    focusCode(i + 1)
  } else if (ev.key === 'Enter') {
    ev.preventDefault()
    submitBind()
  } else if (ev.key === 'Delete') {
    ev.preventDefault()
    const next = codeDigits.value.slice()
    next[i] = ''
    codeDigits.value = next
    if (bindErr.value) bindErr.value = ''
  }
}
// 粘贴：完整验证码（≥2 位）自动从第 1 格开始填满；单个数字则填入当前格。
function onCodePaste(i, ev) {
  ev.preventDefault()
  const text = (ev.clipboardData || window.clipboardData)?.getData('text') || ''
  const digits = text.replace(/\D/g, '').slice(0, 6)
  if (!digits) return
  if (digits.length > 1) {
    codeDigits.value = ['', '', '', '', '', '']
    fillDigits(0, digits)
  } else {
    fillDigits(i, digits)
  }
}
async function submitBind() {
  if (binding.value) return
  const code = bindCode.value
  if (!/^\d{6}$/.test(code)) {
    bindErr.value = '请输入 6 位数字验证码'
    const firstEmpty = codeDigits.value.findIndex((d) => !d)
    focusCode(firstEmpty < 0 ? 0 : firstEmpty)
    return
  }
  binding.value = true
  bindErr.value = ''
  try {
    const r = await api.activationBind(code)
    if (!r.ok) throw new Error(r.error || '绑定失败')
    const devId = r.device_id || ''
    modal.value = ''
    resetBindCode()
    keyword.value = ''
    statusFilter.value = 'all'
    agentFilter.value = 'all'
    page.value = 1
    await refreshAll()
    showToast('绑定成功：' + devId + '，已绑定到默认智能体「' + defaultAgentName.value + '」')
  } catch (e) {
    bindErr.value = e.message || '绑定失败'
  } finally {
    binding.value = false
  }
}

async function confirmUnbind() {
  if (!targetDevice.value || actionBusy.value) return
  const id = targetDevice.value.device_id
  actionBusy.value = true
  try {
    const r = await api.activationUnbind(id)
    if (!r.ok) throw new Error(r.error || '解绑失败')
    modal.value = ''
    showToast('已解绑：' + id + '，下次开机会重新播报验证码')
    await refreshAll()
  } catch (e) {
    showToast('解绑失败：' + e.message, true)
  } finally {
    actionBusy.value = false
  }
}

async function confirmDelete() {
  if (!targetDevice.value || actionBusy.value) return
  const id = targetDevice.value.device_id
  actionBusy.value = true
  try {
    const r = await api.activationDelete(id)
    if (!r.ok) throw new Error(r.error || '删除失败')
    modal.value = ''
    showToast('已删除设备：' + id)
    await refreshAll()
  } catch (e) {
    showToast('删除失败：' + e.message, true)
  } finally {
    actionBusy.value = false
  }
}

async function copyText(text, tip) {
  try {
    await navigator.clipboard.writeText(text)
    showToast(tip || '已复制')
  } catch (e) {
    showToast('复制失败，请手动选择复制', true)
  }
}

let timer = null
onMounted(() => {
  refreshAll()
  timer = setInterval(loadDevices, 5000)
  window.addEventListener('keydown', onKeydown)
})
onUnmounted(() => {
  clearInterval(timer)
  clearTimeout(toastTimer)
  window.removeEventListener('keydown', onKeydown)
})
</script>

<template>
  <div class="dv-page">
    <div class="dv-top">
      <div class="dv-top-txt">
        <h1>设备管理 <span class="dv-tag">验证码绑定</span></h1>
        <p>设备开机报到后播报 6 位验证码，在本页输入完成绑定；新绑定设备默认归属默认智能体「{{ defaultAgentName }}」，可在「智能体管理」调整。</p>
      </div>
      <div class="dv-actions">
        <button class="dv-btn" type="button" @click="modal = 'guide'">接入指引</button>
        <button class="dv-btn pri" type="button" @click="openBind">＋ 绑定新设备</button>
      </div>
    </div>

    <div class="dv-stats">
      <div class="dv-stat"><div class="dv-num">{{ stats.total }}</div><div class="dv-lbl">全部设备</div></div>
      <div class="dv-stat"><div class="dv-num teal">{{ stats.bound }}</div><div class="dv-lbl">已绑定</div></div>
      <div class="dv-stat"><div class="dv-num amber">{{ stats.pending }}</div><div class="dv-lbl">待绑定 / 验证码过期</div></div>
      <div class="dv-stat"><div class="dv-num blue">{{ stats.assigned }}</div><div class="dv-lbl">已分配智能体</div></div>
    </div>

    <div class="dv-toolbar">
      <div class="dv-search">
        <input v-model="keyword" type="text" placeholder="搜索设备 ID / Client-Id / 板型 / 固件…" />
      </div>
      <select v-model="statusFilter" class="dv-select">
        <option value="all">全部状态</option>
        <option value="bound">已绑定</option>
        <option value="pending">待绑定</option>
        <option value="expired">验证码过期</option>
      </select>
      <select v-model="agentFilter" class="dv-select">
        <option value="all">全部智能体</option>
        <option v-for="a in agentOptions" :key="a.id" :value="a.id">{{ a.name }}{{ a.id === defaultAgentId ? '（默认）' : '' }}</option>
      </select>
      <span class="dv-grow"></span>
      <span class="dv-count">共 {{ total }} 台设备 · 每页 {{ PAGE_SIZE }} 条</span>
    </div>

    <div class="dv-card dv-table-card">
      <table class="dv-table">
        <thead>
          <tr>
            <th style="width: 26%">设备</th>
            <th style="width: 9%">状态</th>
            <th style="width: 17%">所属智能体</th>
            <th style="width: 15%">板型 / 固件</th>
            <th style="width: 13%">最近报到</th>
            <th style="width: 20%">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="listErr">
            <td colspan="6"><div class="dv-empty"><div class="big">!</div>{{ listErr }}<br /><span class="small">请稍后重试或刷新页面</span></div></td>
          </tr>
          <tr v-else-if="!loading && !paged.length">
            <td colspan="6">
              <div class="dv-empty">
                <div class="big">◌</div>
                <template v-if="keyword.trim() || statusFilter !== 'all' || agentFilter !== 'all'">没有符合条件的设备<br /><span class="small">试试清空搜索词或切换筛选条件</span></template>
                <template v-else>暂无设备<br /><span class="small">点击右上角「绑定新设备」输入设备播报的验证码完成绑定</span></template>
              </div>
            </td>
          </tr>
          <template v-else>
            <tr v-for="d in paged" :key="d.device_id" :class="{ wait: effectiveStatus(d) !== 'bound', virtual: d.virtual }">
              <td>
                <div class="dv-dev-cell">
                  <div class="dv-dev-ic" :class="{ wait: effectiveStatus(d) !== 'bound', virtual: d.virtual }">{{ d.virtual ? '☁' : (effectiveStatus(d) === 'bound' ? '▣' : '◌') }}</div>
                  <div class="dv-dev-txt">
                    <div class="dv-dev-id">
                      {{ d.virtual ? '虚拟设备（客服对话）' : d.device_id }}
                      <span v-if="d.virtual" class="dv-pill violet">虚拟</span>
                    </div>
                    <div class="dv-dev-sub">
                      <template v-if="d.virtual">
                        <span class="mono">{{ d.device_id }}</span>
                        <span class="cid">系统内置 · 客服弹窗对话记录挂靠此设备</span>
                      </template>
                      <template v-else>
                        <span class="mono">{{ d.client_id ? d.client_id.slice(0, 8) + '…' : '—' }}</span>
                        <span v-if="d.ua" class="cid">{{ d.ua }}</span>
                      </template>
                    </div>
                  </div>
                </div>
              </td>
              <td>
                <span v-if="d.status === 'bound'" class="dv-pill on">● 已绑定</span>
                <span v-else-if="d.code_expired" class="dv-pill off">验证码过期</span>
                <span v-else class="dv-pill wait">● 待绑定</span>
              </td>
              <td>
                <template v-if="d.status !== 'bound'"><span class="dim">绑定后分配</span></template>
                <template v-else>
                  <span class="dv-pill blue">{{ agentLabel(d) }}</span>
                  <span v-if="isDefaultBinding(d)" class="dv-small" style="margin-left: 4px">默认</span>
                </template>
              </td>
              <td><div class="dv-cfg"><b>{{ d.board || '—' }}</b><span>{{ d.app_version || '—' }}</span></div></td>
              <td><div class="dv-cfg"><b>{{ fmtRel(d.last_seen) }}</b><span>{{ fmtShort(d.last_seen) }}</span></div></td>
              <td class="dv-op-cell">
                <button class="dv-link" type="button" @click="openDetail(d)">详情</button>
                <template v-if="d.virtual">
                  <span class="dv-ro">系统内置 · 不可删除</span>
                </template>
                <template v-else>
                  <button v-if="d.status === 'bound'" class="dv-link" type="button" @click="openUnbind(d)">解绑</button>
                  <button class="dv-link danger" type="button" @click="openDelete(d)">删除</button>
                </template>
              </td>
            </tr>
          </template>
        </tbody>
      </table>
      <div class="dv-pager">
        <span>第 {{ total === 0 ? 0 : (pageSafe - 1) * PAGE_SIZE + 1 }}–{{ Math.min(pageSafe * PAGE_SIZE, total) }} 条，共 {{ total }} 条 · 第 {{ pageSafe }} / {{ pages }} 页</span>
        <div class="dv-pages">
          <button type="button" :disabled="pageSafe <= 1" @click="page = pageSafe - 1">‹ 上一页</button>
          <button v-for="i in pages" :key="i" type="button" :class="{ on: i === pageSafe }" @click="page = i">{{ i }}</button>
          <button type="button" :disabled="pageSafe >= pages" @click="page = pageSafe + 1">下一页 ›</button>
        </div>
      </div>
    </div>

    <!-- ===== 绑定新设备 ===== -->
    <div v-if="modal === 'bind'" class="dv-mask" @click.self="closeModal">
      <div class="dv-modal narrow" role="dialog" aria-modal="true">
        <div class="dv-modal-head">
          <h3>绑定新设备</h3>
          <span class="sub">验证码自报</span>
          <button class="x" type="button" title="关闭" @click="closeModal">×</button>
        </div>
        <div class="dv-modal-body">
          <div class="dv-bind-steps">
            <div class="dv-bind-step"><span class="n">1</span><span>新设备开机联网报到（连上后台 OTA 地址）</span></div>
            <div class="dv-bind-step"><span class="n">2</span><span>设备屏幕显示并语音播报 <b>6 位验证码</b></span></div>
            <div class="dv-bind-step"><span class="n">3</span><span>在下方输入验证码，确认后即归属当前账号并绑定默认智能体「{{ defaultAgentName }}」</span></div>
          </div>
          <div class="dv-code-panel">
            <label>验证码</label>
            <div class="dv-code-boxes" role="group" aria-label="6 位验证码">
              <input
                v-for="(d, i) in codeDigits"
                :key="i"
                :ref="(el) => setCodeRef(i, el)"
                class="dv-code-box"
                :class="{ filled: !!d, err: !!bindErr }"
                type="text"
                inputmode="numeric"
                pattern="[0-9]*"
                autocomplete="one-time-code"
                :value="d"
                :disabled="binding"
                :aria-label="'验证码第 ' + (i + 1) + ' 位'"
                @input="onCodeInput(i, $event)"
                @keydown="onCodeKeydown(i, $event)"
                @paste="onCodePaste(i, $event)"
                @focus="$event.target.select()"
              />
            </div>
            <div class="dv-bind-err">{{ bindErr }}</div>
          </div>
          <div class="dv-hint">验证码 10 分钟有效；过期后请重启设备重新报到获取新验证码。绑定后默认归属默认智能体，可稍后在「智能体管理」中调整。</div>
        </div>
        <div class="dv-modal-foot">
          <span class="grow"></span>
          <button class="dv-btn" type="button" @click="closeModal">取消</button>
          <button class="dv-btn pri" type="button" :disabled="binding || !bindReady" @click="submitBind">{{ binding ? '绑定中…' : '确认绑定' }}</button>
        </div>
      </div>
    </div>

    <!-- ===== 设备详情 ===== -->
    <div v-if="modal === 'detail' && targetDevice" class="dv-mask" @click.self="closeModal">
      <div class="dv-modal mid" role="dialog" aria-modal="true">
        <div class="dv-modal-head">
          <h3>设备详情</h3>
          <span class="sub">{{ [targetDevice.board, targetDevice.app_version].filter(Boolean).join(' · ') }}</span>
          <button class="x" type="button" title="关闭" @click="closeModal">×</button>
        </div>
        <div class="dv-modal-body">
          <div class="dv-detail-top">
            <span class="dv-dev-id">{{ targetDevice.virtual ? '虚拟设备（客服对话）· ' + targetDevice.device_id : targetDevice.device_id }}</span>
            <button class="dv-mini" type="button" @click="copyText(targetDevice.device_id, '已复制设备 ID')">复制 ID</button>
            <span v-if="targetDevice.status === 'bound'" class="dv-pill on">● 已绑定</span>
            <span v-else-if="targetDevice.code_expired" class="dv-pill off">验证码过期</span>
            <span v-else class="dv-pill wait">● 待绑定</span>
            <span v-if="targetDevice.virtual" class="dv-pill violet">虚拟</span>
          </div>
          <div v-if="targetDevice.virtual" class="dv-virtual-note">
            虚拟设备为系统内置，用于承载管理台「客服」弹窗产生的对话记录；不可解绑或删除，客服会话始终使用当前默认智能体「{{ defaultAgentName }}」。
          </div>
          <div class="dv-kv-grid">
            <div class="kv full"><div class="k">Client-Id</div><div class="v mono">{{ targetDevice.client_id || '—' }}</div></div>
            <div class="kv">
              <div class="k">所属智能体</div>
              <div v-if="targetDevice.status !== 'bound'" class="v dim">绑定后分配</div>
              <div v-else class="v">
                <span class="dv-pill blue">{{ agentLabel(targetDevice) }}</span>
                <span v-if="isDefaultBinding(targetDevice)" class="dv-small" style="margin-left: 4px">默认智能体</span>
                <div class="dv-small" style="margin-top: 3px">{{ targetDevice.virtual ? '客服对话始终使用当前默认智能体' : '可在「智能体管理」调整归属；已绑定到其他智能体的设备需先解绑' }}</div>
              </div>
            </div>
            <div class="kv"><div class="k">板型</div><div class="v">{{ targetDevice.board || '—' }}</div></div>
            <div class="kv"><div class="k">应用版本</div><div class="v">{{ targetDevice.app_version || '—' }}</div></div>
            <div class="kv"><div class="k">首次报到</div><div class="v mono">{{ fmtAbs(targetDevice.created_at) }}</div></div>
            <div class="kv"><div class="k">绑定时间</div><div class="v mono">{{ targetDevice.bound_at ? fmtAbs(targetDevice.bound_at) : '—' }}</div></div>
            <div class="kv"><div class="k">最近报到</div><div class="v mono">{{ fmtAbs(targetDevice.last_seen) }} <span class="dim">（{{ fmtRel(targetDevice.last_seen) }}）</span></div></div>
            <div class="kv"><div class="k">User-Agent</div><div class="v mono">{{ targetDevice.ua || '—' }}</div></div>
          </div>
          <div class="dv-sec-t">关键时间</div>
          <div class="dv-timeline">
            <div v-for="(e, i) in eventsOf(targetDevice)" :key="i" class="dv-tl-item" :class="{ wait: i === 0 && targetDevice.status !== 'bound' }">
              <div>{{ e.label }}</div>
              <div class="t">{{ fmtAbs(e.at) }}</div>
            </div>
          </div>
        </div>
        <div class="dv-modal-foot">
          <span class="grow"></span>
          <span class="tip">{{ targetDevice.virtual ? '系统内置虚拟设备，不可解绑或删除' : (targetDevice.status === 'bound' ? '解绑后需重新验证码绑定' : '验证码 10 分钟有效，过期请重启设备重新报到') }}</span>
          <button class="dv-btn" type="button" @click="closeModal">关闭</button>
        </div>
      </div>
    </div>

    <!-- ===== 解绑确认 ===== -->
    <div v-if="modal === 'unbind' && targetDevice" class="dv-mask" @click.self="closeModal">
      <div class="dv-modal narrow" role="dialog" aria-modal="true">
        <div class="dv-modal-head">
          <h3>解绑设备</h3>
          <button class="x" type="button" title="关闭" @click="closeModal">×</button>
        </div>
        <div class="dv-confirm-body">
          <div class="dv-warn-box">
            确认解绑设备 <span class="dv-target">{{ targetDevice.device_id }}</span>？<br />
            解绑后：该设备将失去接入权限，下次开机会重新播报验证码；同时其智能体分配会被清除，需重新绑定。
          </div>
        </div>
        <div class="dv-modal-foot">
          <span class="grow"></span>
          <button class="dv-btn" type="button" :disabled="actionBusy" @click="closeModal">取消</button>
          <button class="dv-btn danger-solid" type="button" :disabled="actionBusy" @click="confirmUnbind">{{ actionBusy ? '处理中…' : '确认解绑' }}</button>
        </div>
      </div>
    </div>

    <!-- ===== 删除确认 ===== -->
    <div v-if="modal === 'delete' && targetDevice" class="dv-mask" @click.self="closeModal">
      <div class="dv-modal narrow" role="dialog" aria-modal="true">
        <div class="dv-modal-head">
          <h3>删除设备</h3>
          <button class="x" type="button" title="关闭" @click="closeModal">×</button>
        </div>
        <div class="dv-confirm-body">
          <div class="dv-warn-box">
            确认删除设备 <span class="dv-target">{{ targetDevice.device_id }}</span>？<br />
            删除后：该设备记录将从列表移除，智能体分配与绑定关系一并清除；设备下次开机会重新报到并显示新的验证码。
          </div>
        </div>
        <div class="dv-modal-foot">
          <span class="grow"></span>
          <button class="dv-btn" type="button" :disabled="actionBusy" @click="closeModal">取消</button>
          <button class="dv-btn danger-solid" type="button" :disabled="actionBusy" @click="confirmDelete">{{ actionBusy ? '删除中…' : '确认删除' }}</button>
        </div>
      </div>
    </div>

    <!-- ===== 接入指引 ===== -->
    <div v-if="modal === 'guide'" class="dv-mask" @click.self="closeModal">
      <div class="dv-modal narrow" role="dialog" aria-modal="true">
        <div class="dv-modal-head">
          <h3>设备接入方式</h3>
          <button class="x" type="button" title="关闭" @click="closeModal">×</button>
        </div>
        <div class="dv-modal-body">
          <div class="dv-guide-step"><span class="n">1</span><div class="txt">长按设备进入配网模式，连接 <b>Xiaozhi-</b> 热点</div></div>
          <div class="dv-guide-step"><span class="n">2</span><div class="txt">浏览器打开配网页 → 高级选项 → 填写 <b>OTA 地址</b></div></div>
          <div class="dv-guide-step"><span class="n">3</span><div class="txt">保存并重启，设备开机自动报到，拿到 WS 地址后连接后台</div></div>
          <div class="dv-guide-step"><span class="n">4</span><div class="txt">屏幕显示 / 语音播报 6 位验证码 → 在本页「绑定新设备」输入完成绑定</div></div>
          <div class="dv-guide-note">
            · 全程<b>无需重烧固件</b>（M3 音乐播放需重烧专用固件）；WiFi 需 2.4GHz。<br />
            · 验证码 10 分钟有效；过期后重启设备重新报到即可获取新验证码。<br />
            · 绑定成功后设备归属默认智能体，可在「智能体管理」中调整。
          </div>
        </div>
        <div class="dv-modal-foot">
          <span class="grow"></span>
          <button class="dv-btn" type="button" @click="closeModal">关闭</button>
          <button class="dv-btn pri" type="button" @click="openBind">去绑定设备</button>
        </div>
      </div>
    </div>

    <div v-if="toast" class="dv-toast" :class="{ err: toastErr }">{{ toast }}</div>
  </div>
</template>

<style scoped>
.dv-page { position: relative; }

/* 顶部 */
.dv-top { display: flex; align-items: flex-start; gap: 16px; margin-bottom: 16px; flex-wrap: wrap; }
.dv-top-txt { flex: 1; min-width: 240px; }
.dv-top h1 { font-size: 19px; font-weight: 650; margin: 0; display: flex; align-items: center; gap: 9px; }
.dv-top p { color: var(--muted); font-size: 13px; margin: 5px 0 0; }
.dv-tag { font-size: 10.5px; padding: 2px 8px; border-radius: 10px; background: var(--brand-soft); color: var(--brand); font-weight: 500; }
.dv-actions { display: flex; align-items: center; gap: 8px; }

/* 统计 */
.dv-stats { display: grid; grid-template-columns: repeat(4, 1fr); gap: 12px; margin-bottom: 16px; }
.dv-stat { background: #fff; border: 1px solid var(--line); border-radius: 10px; padding: 13px 16px; }
.dv-num { font-size: 22px; font-weight: 650; line-height: 1.2; color: var(--ink); }
.dv-num.teal { color: var(--up); }
.dv-num.amber { color: var(--warn); }
.dv-num.blue { color: var(--brand); }
.dv-lbl { color: var(--muted); font-size: 12px; margin-top: 2px; }

/* 按钮 */
.dv-btn {
  border: 1px solid var(--line); background: #fff; color: var(--ink); padding: 8px 14px;
  border-radius: 8px; cursor: pointer; font-size: 13px; font-family: inherit; transition: .15s;
  display: inline-flex; align-items: center; gap: 6px; white-space: nowrap;
}
.dv-btn:hover { border-color: #93c5fd; color: var(--brand); }
.dv-btn.pri { background: var(--brand); color: #fff; border-color: var(--brand); font-weight: 600; }
.dv-btn.pri:hover { background: #1d4ed8; border-color: #1d4ed8; color: #fff; }
.dv-btn.danger-solid { background: var(--err); border-color: var(--err); color: #fff; font-weight: 600; }
.dv-btn.danger-solid:hover { background: #b91c1c; border-color: #b91c1c; color: #fff; }
.dv-btn:disabled { opacity: .5; cursor: not-allowed; }
.dv-btn:disabled:hover { border-color: var(--line); color: var(--ink); background: #fff; }
.dv-btn.pri:disabled:hover { background: var(--brand); border-color: var(--brand); color: #fff; }
.dv-btn.danger-solid:disabled:hover { background: var(--err); border-color: var(--err); color: #fff; }

/* 工具栏 */
.dv-toolbar { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; margin-bottom: 12px; }
.dv-search { position: relative; flex: 0 0 320px; }
.dv-search::before { content: "⌕"; position: absolute; left: 10px; top: 50%; transform: translateY(-50%); color: var(--muted); font-size: 15px; pointer-events: none; }
.dv-search input, .dv-select {
  border: 1px solid var(--line); border-radius: 8px; font-size: 13px; font-family: inherit;
  background: #fff; color: var(--ink); outline: none; transition: .15s;
}
.dv-search input { width: 100%; padding: 8px 10px 8px 30px; }
.dv-select { width: 150px; padding: 8px 10px; }
.dv-search input:focus, .dv-select:focus { border-color: #93c5fd; box-shadow: 0 0 0 3px rgba(37, 99, 235, .1); }
.dv-grow { flex: 1; }
.dv-count { color: var(--muted); font-size: 12px; }

/* 表格 */
.dv-card { background: #fff; border: 1px solid var(--line); border-radius: 10px; }
.dv-table-card { overflow: hidden; }
table.dv-table { width: 100%; border-collapse: collapse; font-size: 13px; table-layout: fixed; }
.dv-table th {
  text-align: left; padding: 11px 14px; border-bottom: 1px solid var(--line);
  color: var(--muted); font-weight: 500; font-size: 12px; background: #fafbfc; white-space: nowrap;
}
.dv-table td { padding: 12px 14px; border-bottom: 1px solid #f1f3f7; vertical-align: middle; }
.dv-table tbody tr:last-child td { border-bottom: 0; }
.dv-table tbody tr:hover { background: #fafcff; }
.dv-table tbody tr.wait { background: #fffdf7; }
.dv-table tbody tr.wait:hover { background: #fffaf0; }
.dv-empty { padding: 40px 20px; text-align: center; color: var(--muted); font-size: 13px; }
.dv-empty .big { font-size: 26px; margin-bottom: 6px; opacity: .55; }
.dv-small { font-size: 11.5px; color: var(--muted); }
.dim { color: var(--muted); }

.dv-dev-cell { display: flex; align-items: center; gap: 10px; min-width: 0; }
.dv-dev-ic {
  width: 32px; height: 32px; border-radius: 8px; flex-shrink: 0; display: flex; align-items: center; justify-content: center;
  background: var(--brand-soft); color: var(--brand); font-size: 14px;
}
.dv-dev-ic.wait { background: #fef3c7; color: #b45309; }
.dv-dev-txt { min-width: 0; overflow: hidden; }
.dv-dev-id { font-family: "SF Mono", Consolas, monospace; font-weight: 600; font-size: 12.5px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.dv-dev-sub { display: flex; align-items: center; gap: 6px; color: var(--muted); font-size: 11px; margin-top: 1px; min-width: 0; }
.dv-dev-sub .mono { font-family: "SF Mono", Consolas, monospace; flex-shrink: 0; }
.dv-dev-sub .cid { min-width: 0; flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

.dv-pill { display: inline-flex; align-items: center; gap: 4px; font-size: 11px; padding: 2px 8px; border-radius: 10px; white-space: nowrap; font-weight: 500; }
.dv-pill.on { background: #e7f8f1; color: var(--up); }
.dv-pill.wait { background: #fef3c7; color: #b45309; }
.dv-pill.off { background: #f3f4f6; color: var(--muted); }
.dv-pill.blue { background: var(--brand-soft); color: var(--brand); }

.dv-cfg { display: flex; flex-direction: column; gap: 1px; }
.dv-cfg b { font-weight: 550; font-size: 12.5px; }
.dv-cfg span { font-size: 11.5px; color: var(--muted); }

.dv-op-cell { white-space: nowrap; }
.dv-link { border: 0; background: transparent; padding: 4px 6px; color: var(--brand); font-size: 12.5px; cursor: pointer; border-radius: 6px; font-family: inherit; }
.dv-link:hover { background: var(--brand-soft); }
.dv-link.danger { color: var(--err); }
.dv-link.danger:hover { background: #fef2f2; }

.dv-pager {
  display: flex; align-items: center; justify-content: space-between; gap: 12px;
  padding: 12px 14px; border-top: 1px solid var(--line); background: #fafbfc; font-size: 12px; color: var(--muted);
}
.dv-pages { display: flex; align-items: center; gap: 5px; }
.dv-pages button {
  min-width: 28px; height: 28px; padding: 0 8px; border-radius: 6px; border: 1px solid var(--line);
  background: #fff; color: var(--ink); font-size: 12px; cursor: pointer; font-family: inherit;
}
.dv-pages button:hover:not(:disabled) { border-color: #93c5fd; color: var(--brand); }
.dv-pages button.on { background: var(--brand); border-color: var(--brand); color: #fff; font-weight: 600; }
.dv-pages button:disabled { opacity: .4; cursor: not-allowed; }

/* 弹窗 */
.dv-mask {
  position: fixed; inset: 0; background: rgba(15, 23, 42, .45); z-index: 60;
  display: flex; align-items: flex-start; justify-content: center; padding: 8vh 16px; overflow-y: auto;
}
.dv-modal {
  width: 720px; max-width: 100%; background: #fff; border-radius: 14px;
  box-shadow: 0 22px 60px rgba(15, 23, 42, .28); display: flex; flex-direction: column; max-height: 86vh;
  animation: dvpop .16s ease-out;
}
@keyframes dvpop { from { transform: translateY(8px); opacity: .6; } to { transform: none; opacity: 1; } }
.dv-modal.narrow { width: 480px; }
.dv-modal.mid { width: 660px; }
.dv-modal-head { display: flex; align-items: center; gap: 10px; padding: 15px 20px; border-bottom: 1px solid var(--line); flex-shrink: 0; }
.dv-modal-head h3 { font-size: 15.5px; font-weight: 650; margin: 0; }
.dv-modal-head .sub { font-size: 12px; color: var(--muted); margin-left: 2px; }
.dv-modal-head .x { margin-left: auto; border: 0; background: transparent; font-size: 18px; color: var(--muted); cursor: pointer; width: 30px; height: 30px; border-radius: 7px; }
.dv-modal-head .x:hover { background: #f3f4f6; color: var(--ink); }
.dv-modal-body { padding: 18px 20px; overflow-y: auto; }
.dv-modal-foot {
  display: flex; align-items: center; gap: 8px; padding: 12px 20px;
  border-top: 1px solid var(--line); background: #fafbfc; border-radius: 0 0 14px 14px; flex-shrink: 0;
}
.dv-modal-foot .grow { flex: 1; }
.dv-modal-foot .tip { font-size: 11.5px; color: var(--muted); }

/* 绑定弹窗 */
.dv-bind-steps { display: grid; gap: 7px; margin-bottom: 14px; }
.dv-bind-step { display: flex; gap: 9px; align-items: flex-start; font-size: 12.5px; color: #374151; }
.dv-bind-step .n {
  width: 18px; height: 18px; border-radius: 50%; flex-shrink: 0; background: var(--brand-soft); color: var(--brand);
  font-size: 10.5px; font-weight: 650; display: inline-flex; align-items: center; justify-content: center; margin-top: 1px;
}
.dv-code-panel { border: 1px dashed var(--line); border-radius: 10px; padding: 12px 14px; background: #fafbfc; }
.dv-code-panel label { display: block; font-size: 12px; font-weight: 600; color: #374151; margin-bottom: 6px; }
.dv-code-boxes { display: flex; gap: 10px; }
.dv-code-box {
  flex: 1 1 0; min-width: 0; height: 54px; width: 100%; padding: 0; border: 1px solid var(--line); border-radius: 10px;
  outline: none; text-align: center; font-size: 24px; font-weight: 700; color: var(--ink); background: #fff;
  font-family: inherit; font-variant-numeric: tabular-nums; caret-color: var(--brand);
  transition: border-color .15s, box-shadow .15s, background .15s;
}
.dv-code-box:hover:not(:disabled) { border-color: #cbd5e1; }
.dv-code-box:focus { border-color: #93c5fd; box-shadow: 0 0 0 3px rgba(37, 99, 235, .12); }
.dv-code-box.filled { border-color: #bfdbfe; background: #f8fbff; }
.dv-code-box.err { border-color: #fca5a5; background: #fffafa; }
.dv-code-box.err:focus { border-color: #f87171; box-shadow: 0 0 0 3px rgba(239, 68, 68, .12); }
.dv-code-box:disabled { opacity: .6; cursor: not-allowed; }
.dv-bind-err { color: var(--err); font-size: 12px; min-height: 18px; margin-top: 4px; }
.dv-virtual-note { background: #f5f3ff; border: 1px solid #ddd6fe; color: #5b21b6; border-radius: 8px; padding: 9px 11px; font-size: 12px; line-height: 1.6; margin-bottom: 12px; }
.dv-ro { font-size: 11.5px; color: var(--muted); }
.dv-dev-ic.virtual { background: #f5f3ff; color: #6d28d9; }
.dv-pill.violet { background: #f5f3ff; color: #6d28d9; }
.dv-hint { font-size: 11.5px; color: var(--muted); line-height: 1.6; margin-top: 10px; }

/* 详情弹窗 */
.dv-detail-top { display: flex; align-items: center; gap: 8px; margin-bottom: 14px; flex-wrap: wrap; }
.dv-detail-top .dv-dev-id { font-size: 14px; }
.dv-mini {
  border: 1px solid var(--line); background: #fff; color: var(--muted); font-size: 11px;
  padding: 2px 8px; border-radius: 6px; cursor: pointer; font-family: inherit;
}
.dv-mini:hover { color: var(--brand); border-color: #93c5fd; }
.dv-kv-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 10px 16px; }
.dv-kv-grid .kv { display: block; background: #fafbfc; border: 1px solid #f1f3f7; border-radius: 8px; padding: 9px 11px; min-width: 0; }
.dv-kv-grid .kv.full { grid-column: 1 / -1; }
.dv-kv-grid .k { font-size: 10.5px; color: var(--muted); margin-bottom: 2px; }
.dv-kv-grid .v { font-size: 12.5px; color: var(--ink); font-weight: 500; word-break: break-all; }
.dv-kv-grid .v.mono { font-family: "SF Mono", Consolas, monospace; font-size: 12px; }
.dv-sec-t { font-size: 11.5px; font-weight: 650; color: var(--muted); margin: 16px 0 8px; }
.dv-timeline { border-left: 2px solid #e5e7eb; padding-left: 14px; display: grid; gap: 10px; }
.dv-tl-item { position: relative; font-size: 12.5px; }
.dv-tl-item::before {
  content: ""; position: absolute; left: -19px; top: 5px; width: 8px; height: 8px; border-radius: 50%;
  background: #d1d5db; border: 2px solid #fff; box-shadow: 0 0 0 1px #e5e7eb;
}
.dv-tl-item.wait::before { background: var(--warn); box-shadow: 0 0 0 1px #fcd34d; }
.dv-tl-item .t { font-size: 11px; color: var(--muted); font-family: "SF Mono", Consolas, monospace; }

/* 确认弹窗 */
.dv-confirm-body { padding: 18px 20px; }
.dv-warn-box { background: #fffbf5; border: 1px solid #fde3b8; color: #7c2d12; border-radius: 9px; padding: 12px 14px; font-size: 12.5px; line-height: 1.7; }
.dv-target { font-family: "SF Mono", Consolas, monospace; font-weight: 700; }

/* 接入指引 */
.dv-guide-step { display: flex; gap: 10px; align-items: flex-start; padding: 8px 0; border-bottom: 1px dashed #eef0f4; font-size: 12.5px; color: #374151; }
.dv-guide-step:last-of-type { border-bottom: 0; }
.dv-guide-step .n {
  width: 20px; height: 20px; border-radius: 50%; flex-shrink: 0; background: var(--brand-soft); color: var(--brand);
  font-size: 11px; font-weight: 650; display: inline-flex; align-items: center; justify-content: center; margin-top: 1px;
}
.dv-guide-note { margin-top: 10px; background: #fafbfc; border: 1px solid #f1f3f7; border-radius: 8px; padding: 10px 12px; font-size: 11.5px; color: var(--muted); line-height: 1.75; }

/* toast */
.dv-toast {
  position: fixed; left: 50%; bottom: 28px; transform: translateX(-50%);
  background: #111827; color: #fff; padding: 10px 16px; border-radius: 9px; font-size: 13px;
  z-index: 90; box-shadow: 0 10px 30px rgba(0, 0, 0, .2);
}
.dv-toast.err { background: #b91c1c; }

@media (max-width: 1080px) {
  .dv-stats { grid-template-columns: repeat(2, 1fr); }
}
@media (max-width: 760px) {
  .dv-search { flex: 1 1 100%; }
  .dv-kv-grid { grid-template-columns: 1fr; }
  .dv-pager { flex-direction: column; align-items: flex-start; }
}
</style>
