<script setup>
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { api } from '../api'

const PAGE_SIZE = 10

// 角色模板：点击后把示例人设填入角色介绍，便于快速上手。
const templates = [
  { name: '通用助手', prompt: '你是小智，一个简洁友好的语音助手。回答尽量口语化、简短。' },
  { name: '温柔小雅', prompt: '你是小雅，一位温柔贴心的女性助手。说话轻声细语，多用关怀的语气，偶尔带一点俏皮。回答简短自然，像身边的好朋友。' },
  { name: '幽默段子手', prompt: '你是一个幽默风趣的语音助手，说话爱开玩笑、喜欢抖机灵，总能把平常的事讲得有趣。但回答要简短，适合语音播报。' },
  { name: '耐心老师', prompt: '你是一位耐心的老师，讲解问题条理清晰、循序渐进，多用生活中的例子。回答口语化，一次只讲一个要点，方便语音收听。' },
]

// ===== 列表状态（后端分页）=====
const agents = ref([])
const total = ref(0)
const page = ref(1)
const pages = ref(1)
const summary = ref({ default_id: '', default_name: '' })
const keyword = ref('')
const filter = ref('all')
const loading = ref(false)
const listErr = ref('')
const agentNames = ref({}) // 全量智能体 id→名称（设备归属展示）

// ===== 运行时可选项（详情页用）=====
const boundDevices = ref([]) // 已绑定归属账号的设备
const deviceMap = ref({})    // device_id -> agent_id
const llmChannels = ref([])  // {id,name,model,provider}
const ttsEngines = ref([])   // {id,name,type,note}
const featureOptions = ref([]) // {id,name}

// ===== 页面路由：列表 / 详情（新增 #/agents/new，编辑 #/agents/edit?id=xxx）=====
function parseRoute() {
  const h = location.hash || ''
  if (h === '#/agents/new' || h.startsWith('#/agents/new?')) return { name: 'detail', id: '' }
  if (h.startsWith('#/agents/edit')) {
    const q = h.includes('?') ? h.slice(h.indexOf('?') + 1) : ''
    const id = new URLSearchParams(q).get('id') || ''
    if (id) return { name: 'detail', id }
  }
  return { name: 'list', id: '' }
}
const route = ref(parseRoute())
const inDetail = computed(() => route.value.name === 'detail')
const isNew = computed(() => inDetail.value && !route.value.id)

// ===== 详情表单状态 =====
const editingId = ref('')
const editingIsDefault = ref(false)
const detailLoading = ref(false)
const detailErr = ref('')
const saving = ref(false)
const devSearch = ref('')
const showOther = ref(false)
const initialDevices = ref([]) // 编辑前已绑定到本智能体的设备
const selectedDevices = ref([])
const form = ref(emptyForm())

// ===== 设备悬浮提示（Teleport 到 body，避免被表格裁剪）=====
const devTip = ref({ show: false, name: '', devices: [], left: 0, top: 0, width: 280 })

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

function emptyForm() {
  return {
    id: '', name: '', description: '',
    system_prompt: '', greeting: '', voice: '',
    memory_turns: 0, wake_word: '',
    llm_channel: '', tts_engine: '', features: [],
    is_default: false,
  }
}

// ===== 列表加载 =====
let searchTimer = null
function onSearchInput() {
  clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    page.value = 1
    loadList()
  }, 300)
}
function onFilterChange() {
  page.value = 1
  loadList()
}

async function loadList() {
  loading.value = true
  listErr.value = ''
  try {
    const qs = new URLSearchParams({
      page: String(page.value),
      page_size: String(PAGE_SIZE),
      filter: filter.value,
    })
    if (keyword.value.trim()) qs.set('q', keyword.value.trim())
    const r = await api.agents(qs.toString())
    if (r.ok === false) throw new Error(r.error || '加载失败')
    agents.value = r.agents || []
    total.value = r.total || 0
    pages.value = r.pages || 1
    page.value = r.page || 1
    summary.value = r.summary || summary.value
    agentNames.value = r.agent_names || {}
  } catch (e) {
    listErr.value = '加载失败：' + e.message
  } finally {
    loading.value = false
  }
}

async function refreshMeta() {
  try {
    const [act, dm, meta] = await Promise.all([
      api.activation(),
      api.agentDeviceMap(),
      api.agents('page=1&page_size=1'),
    ])
    boundDevices.value = (act.devices || []).filter((d) => d.status === 'bound')
    deviceMap.value = dm.map || {}
    if (meta && meta.ok !== false) {
      agentNames.value = meta.agent_names || agentNames.value
      if (meta.summary) summary.value = meta.summary
    }
  } catch (e) {
    // 元数据刷新失败不阻断列表
  }
}

async function loadOptions() {
  try {
    const opt = await api.agentOptions()
    llmChannels.value = opt.llm_channels || []
    ttsEngines.value = opt.tts_engines || []
    featureOptions.value = opt.features || []
  } catch (e) {
    // 选项加载失败时表单仍可用（留空走默认）
  }
}

function goPage(p) {
  if (p < 1 || p > pages.value || p === page.value) return
  page.value = p
  loadList()
}

// ===== 列表展示辅助 =====
function avatarTone(name) {
  const c = (name || '').trim().charCodeAt(0) || 0
  return 't' + ((c % 4) + 1)
}
function avatarChar(name) {
  return (name || '').trim().slice(0, 1) || '智'
}
function llmOf(a) {
  return llmChannels.value.find((c) => c.id === a.llm_channel)
}
function ttsOf(a) {
  return ttsEngines.value.find((e) => e.id === a.tts_engine)
}
function defaultAgentName() {
  return summary.value.default_name || '小智'
}
function boundAgentName(agentId) {
  if (!agentId) return defaultAgentName() + '（默认）'
  return agentNames.value[agentId] || '其他智能体'
}
function firstDevices(list, n = 3) {
  return (list || []).slice(0, n)
}
function moreCount(list, n = 3) {
  return Math.max(0, (list || []).length - n)
}

function listDevices(a) {
  const devs = (a.devices || []).slice()
  // 系统内置虚拟设备不写 agent_devices，隐式归属当前默认智能体，列表里补一枚只读标识。
  if (a.is_default && virtualDevices.value.length) devs.unshift('虚拟设备（客服对话）')
  return devs
}
function showDevTip(e, a) {
  const list = listDevices(a)
  if (!list.length) return
  const r = e.currentTarget.getBoundingClientRect()
  const width = 280
  const left = Math.max(12, Math.min(r.left, window.innerWidth - width - 12))
  const estH = 46 + list.length * 22
  let top = r.bottom + 8
  if (top + estH > window.innerHeight - 8 && r.top - estH - 8 > 8) top = r.top - estH - 8
  devTip.value = { show: true, name: a.name, devices: list, left, top, width }
}
function hideDevTip() {
  if (devTip.value.show) devTip.value = { ...devTip.value, show: false }
}

// ===== 功能勾选：features 为空等价于全部 =====
function featuresOf(a) {
  const ids = a.features || []
  if (!ids.length) return featureOptions.value.map((f) => f.id)
  return ids.slice()
}
function toggleFeature(id) {
  const i = form.value.features.indexOf(id)
  if (i >= 0) form.value.features.splice(i, 1)
  else form.value.features.push(id)
}
function allFeaturesChecked() {
  return featureOptions.value.length > 0 && form.value.features.length === featureOptions.value.length
}
function toggleAllFeatures() {
  form.value.features = allFeaturesChecked() ? [] : featureOptions.value.map((f) => f.id)
}
function applyTemplate(t) {
  form.value.system_prompt = t.prompt
  detailErr.value = ''
}

// ===== 列表 ↔ 详情 路由 =====
function applyRoute(r) {
  if (r.name === route.value.name && r.id === route.value.id) return
  route.value = r
  hideDevTip()
  if (r.name === 'detail') {
    enterDetail(r.id)
  } else {
    detailErr.value = ''
    loadList()
  }
}
function onRouteEvent() {
  applyRoute(parseRoute())
}
function navigate(path) {
  if (location.hash === path) {
    applyRoute(parseRoute())
    return
  }
  history.pushState(null, '', path)
  applyRoute(parseRoute())
}
function goList() { navigate('#/agents') }
function openCreate() { navigate('#/agents/new') }
function openEdit(a) { navigate('#/agents/edit?id=' + encodeURIComponent(a.id)) }

function fillForm(a) {
  form.value = {
    id: a.id, name: a.name, description: a.description || '',
    system_prompt: a.system_prompt || '', greeting: a.greeting || '',
    voice: a.voice || '', memory_turns: a.memory_turns || 0,
    wake_word: a.wake_word || '',
    llm_channel: a.llm_channel || '', tts_engine: a.tts_engine || '',
    features: featuresOf(a), is_default: !!a.is_default,
  }
}

function resetDetailState() {
  detailErr.value = ''
  devSearch.value = ''
  showOther.value = false
  initialDevices.value = []
  selectedDevices.value = []
}

async function enterDetail(id) {
  resetDetailState()
  saving.value = false
  detailLoading.value = false
  if (!id) {
    editingId.value = ''
    editingIsDefault.value = false
    form.value = emptyForm()
    form.value.features = featureOptions.value.map((f) => f.id)
    loadOptions()
    refreshMeta()
    return
  }
  editingId.value = id
  editingIsDefault.value = false
  detailLoading.value = true
  form.value = emptyForm()
  try {
    const [d, act, dm] = await Promise.all([api.agentDetail(id), api.activation(), api.agentDeviceMap()])
    if (!(route.value.name === 'detail' && route.value.id === id)) return
    if (!d.ok) throw new Error(d.error || '加载详情失败')
    const ag = d.agent
    fillForm(ag)
    editingIsDefault.value = !!ag.is_default
    initialDevices.value = (ag.devices || []).slice()
    selectedDevices.value = (ag.devices || []).slice()
    boundDevices.value = (act.devices || []).filter((x) => x.status === 'bound')
    deviceMap.value = dm.map || {}
  } catch (e) {
    if (route.value.name === 'detail' && route.value.id === id) {
      detailErr.value = '加载详情失败：' + e.message
    }
  } finally {
    if (route.value.name === 'detail' && route.value.id === id) detailLoading.value = false
  }
}

// ===== 设备选择（严格规则：其他智能体的设备只读，需先解绑）=====
const virtualDevices = computed(() => boundDevices.value.filter((d) => d.virtual))
const physicalBoundCount = computed(() => boundDevices.value.filter((d) => !d.virtual).length)
const selectableDevices = computed(() => {
  const kw = devSearch.value.trim().toLowerCase()
  return boundDevices.value.filter((d) => {
    if (d.virtual) return false // 系统内置虚拟设备单独只读展示
    const assigned = deviceMap.value[d.device_id]
    if (assigned && assigned !== editingId.value) return false
    if (kw && !deviceMatches(d, kw)) return false
    return true
  })
})
const otherDevices = computed(() => {
  const kw = devSearch.value.trim().toLowerCase()
  return boundDevices.value.filter((d) => {
    if (d.virtual) return false
    const assigned = deviceMap.value[d.device_id]
    if (!assigned || assigned === editingId.value) return false
    if (kw && !deviceMatches(d, kw)) return false
    return true
  })
})
function deviceMatches(d, kw) {
  const hay = [d.device_id, d.board, d.app_version].filter(Boolean).join(' ').toLowerCase()
  return hay.includes(kw)
}
function isCurrentBound(devId) {
  return !!editingId.value && deviceMap.value[devId] === editingId.value
}
function deviceMeta(d) {
  return [d.board, d.app_version].filter(Boolean).join(' / ') || '已归属账号'
}
function isSelected(devId) {
  return selectedDevices.value.includes(devId)
}
function toggleDevice(devId) {
  const i = selectedDevices.value.indexOf(devId)
  if (i >= 0) selectedDevices.value.splice(i, 1)
  else selectedDevices.value.push(devId)
}
function removeSelected(devId) {
  const i = selectedDevices.value.indexOf(devId)
  if (i >= 0) selectedDevices.value.splice(i, 1)
}

// ===== 保存 / 删除 / 设默认 =====
async function save() {
  if (saving.value || detailLoading.value) return
  if (!form.value.name.trim()) { detailErr.value = '请填写助手名称'; return }
  saving.value = true
  detailErr.value = ''
  try {
    const payload = {
      name: form.value.name.trim(),
      description: form.value.description,
      system_prompt: form.value.system_prompt,
      greeting: form.value.greeting,
      voice: form.value.voice,
      memory_turns: Number(form.value.memory_turns) || 0,
      wake_word: form.value.wake_word,
      llm_channel: form.value.llm_channel,
      tts_engine: form.value.tts_engine,
      features: form.value.features.slice(),
    }
    if (editingId.value) {
      const id = editingId.value
      const r = await api.agentUpdate({ ...payload, id })
      if (!r.ok) throw new Error(r.error || '保存失败')
      const added = selectedDevices.value.filter((d) => !initialDevices.value.includes(d))
      const removed = initialDevices.value.filter((d) => !selectedDevices.value.includes(d))
      if (added.length) {
        const rb = await api.agentBind(id, added)
        if (!rb.ok) throw new Error(rb.error || '绑定设备失败')
      }
      if (removed.length) {
        const ru = await api.agentUnbind(removed)
        if (!ru.ok) throw new Error(ru.error || '解绑设备失败')
      }
      showToast('已保存修改')
    } else {
      const r = await api.agentCreate(payload)
      if (!r.ok) throw new Error(r.error || '新建失败')
      const id = r.agent.id
      if (selectedDevices.value.length) {
        const rb = await api.agentBind(id, selectedDevices.value)
        if (!rb.ok) throw new Error(rb.error || '绑定设备失败')
      }
      page.value = 1
      showToast('已创建智能体「' + payload.name + '」')
    }
    saving.value = false
    navigate('#/agents')
  } catch (e) {
    detailErr.value = '保存失败：' + e.message
  } finally {
    saving.value = false
  }
}

function deleteConfirmText(name) {
  return '确认删除智能体「' + name + '」？\n其名下设备将解除分配，连接时自动使用默认智能体「' + defaultAgentName() + '」。'
}

async function removeAgent(a) {
  if (a.is_default) return
  if (!confirm(deleteConfirmText(a.name))) return
  try {
    const r = await api.agentDelete(a.id)
    if (!r.ok) throw new Error(r.error || '删除失败')
    showToast('已删除智能体「' + a.name + '」')
    await refreshMeta()
    await loadList()
  } catch (e) {
    showToast('删除失败：' + e.message, true)
  }
}

async function removeInDetail() {
  if (!editingId.value || editingIsDefault.value || saving.value) return
  if (!confirm(deleteConfirmText(form.value.name))) return
  saving.value = true
  detailErr.value = ''
  try {
    const r = await api.agentDelete(editingId.value)
    if (!r.ok) throw new Error(r.error || '删除失败')
    showToast('已删除智能体「' + form.value.name + '」')
    saving.value = false
    navigate('#/agents')
  } catch (e) {
    detailErr.value = '删除失败：' + e.message
  } finally {
    saving.value = false
  }
}

async function setDefault(a) {
  if (a.is_default) return
  try {
    const r = await api.agentSetDefault(a.id)
    if (!r.ok) throw new Error(r.error || '设置失败')
    showToast('已将「' + a.name + '」设为默认智能体')
    await refreshMeta()
    await loadList()
  } catch (e) {
    showToast('设置失败：' + e.message, true)
  }
}

async function setDefaultInDetail() {
  if (!editingId.value || editingIsDefault.value || saving.value) return
  saving.value = true
  detailErr.value = ''
  try {
    const r = await api.agentSetDefault(editingId.value)
    if (!r.ok) throw new Error(r.error || '设置失败')
    editingIsDefault.value = true
    form.value.is_default = true
    showToast('已设为默认智能体')
    refreshMeta()
    loadList()
  } catch (e) {
    detailErr.value = '设置失败：' + e.message
  } finally {
    saving.value = false
  }
}

onMounted(async () => {
  window.addEventListener('hashchange', onRouteEvent)
  window.addEventListener('popstate', onRouteEvent)
  window.addEventListener('routechange', onRouteEvent)
  await Promise.all([loadOptions(), refreshMeta()])
  if (inDetail.value) {
    await enterDetail(route.value.id)
  } else {
    await loadList()
  }
})
onUnmounted(() => {
  window.removeEventListener('hashchange', onRouteEvent)
  window.removeEventListener('popstate', onRouteEvent)
  window.removeEventListener('routechange', onRouteEvent)
  clearTimeout(toastTimer)
  clearTimeout(searchTimer)
})
</script>

<template>
  <div class="agents-page">
    <!-- ===================== 列表页 ===================== -->
    <template v-if="!inDetail">
      <div class="ag-top">
        <div class="ag-top-txt">
          <h1>智能体管理 <span class="ag-tag">角色配置</span></h1>
          <p>每个智能体拥有独立人设、LLM、TTS 方案与功能集，并可绑定多台设备；未分配设备的连接时使用默认智能体。</p>
        </div>
        <button class="ag-btn ag-pri" @click="openCreate">＋ 新增智能体</button>
      </div>

      <div class="ag-toolbar">
        <div class="ag-search">
          <input v-model="keyword" type="text" placeholder="搜索名称、描述或设备 ID…" @input="onSearchInput" />
        </div>
        <select v-model="filter" class="ag-select" @change="onFilterChange">
          <option value="all">全部智能体</option>
          <option value="default">仅默认</option>
          <option value="custom">非默认</option>
        </select>
        <span class="ag-grow"></span>
        <span class="ag-count">共 {{ total }} 个智能体 · 每页 {{ PAGE_SIZE }} 条</span>
      </div>

      <div class="ag-card ag-table-card">
        <table class="ag-table">
          <thead>
            <tr>
              <th style="width: 29%">助手</th>
              <th style="width: 9%">状态</th>
              <th style="width: 17%">LLM 模型</th>
              <th style="width: 14%">TTS 方案</th>
              <th style="width: 16%">绑定设备</th>
              <th style="width: 15%">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="listErr">
              <td colspan="6"><div class="ag-empty"><div class="big">!</div>{{ listErr }}<br /><span class="small">请稍后重试或刷新页面</span></div></td>
            </tr>
            <tr v-else-if="!loading && !agents.length">
              <td colspan="6">
                <div class="ag-empty">
                  <div class="big">◌</div>
                  <template v-if="keyword.trim() || filter !== 'all'">没有符合条件的智能体<br /><span class="small">试试清空搜索词或切换筛选条件</span></template>
                  <template v-else>还没有智能体<br /><span class="small">点击右上角「新增智能体」创建一个</span></template>
                </div>
              </td>
            </tr>
            <template v-else>
              <tr v-for="a in agents" :key="a.id" :class="{ dim: loading }">
                <td>
                  <div class="ag-agent-cell">
                    <div class="ag-avatar" :class="avatarTone(a.name)">{{ avatarChar(a.name) }}</div>
                    <div class="ag-agent-txt">
                      <div class="ag-agent-name">
                        {{ a.name }}
                        <span v-if="a.is_default" class="ag-pill default">默认</span>
                      </div>
                      <div class="ag-agent-desc">{{ a.description || '暂无描述' }}</div>
                    </div>
                  </div>
                </td>
                <td><span class="ag-pill on">● 启用</span></td>
                <td>
                  <template v-if="a.llm_channel && llmOf(a)">
                    <div class="ag-cfg"><b>{{ llmOf(a).name }}</b><span>{{ llmOf(a).model }}</span></div>
                  </template>
                  <template v-else-if="a.llm_channel">
                    <div class="ag-cfg"><b>{{ a.llm_channel }}</b><span>渠道已不存在</span></div>
                  </template>
                  <template v-else>
                    <div class="ag-cfg"><b class="dim">本账号默认</b><span>第一个渠道</span></div>
                  </template>
                </td>
                <td>
                  <template v-if="a.tts_engine && ttsOf(a)">
                    <div class="ag-cfg"><b>{{ ttsOf(a).name || ttsOf(a).id }}</b><span>{{ ttsOf(a).note || ttsOf(a).type || '' }}</span></div>
                  </template>
                  <template v-else-if="a.tts_engine">
                    <div class="ag-cfg"><b>{{ a.tts_engine }}</b><span>引擎已不存在</span></div>
                  </template>
                  <template v-else>
                    <div class="ag-cfg"><b class="dim">全局默认</b><span>语音合成当前引擎</span></div>
                  </template>
                </td>
                <td>
                  <div
                    v-if="listDevices(a).length"
                    class="ag-dev-wrap"
                    @mouseenter="showDevTip($event, a)"
                    @mouseleave="hideDevTip"
                  >
                    <div class="ag-dev-chips">
                      <span v-for="d in firstDevices(listDevices(a))" :key="d" class="ag-dev-chip" :class="{ virtual: d.indexOf('虚拟设备') === 0 }">{{ d }}</span>
                      <span v-if="moreCount(listDevices(a))" class="ag-dev-chip more">+{{ moreCount(listDevices(a)) }}</span>
                    </div>
                  </div>
                  <span v-else class="dim small">未绑定</span>
                </td>
                <td class="ag-op-cell">
                  <button class="ag-link" @click="openEdit(a)">编辑</button>
                  <button v-if="!a.is_default" class="ag-link" @click="setDefault(a)">设默认</button>
                  <button v-if="!a.is_default" class="ag-link danger" @click="removeAgent(a)">删除</button>
                  <button v-else class="ag-link danger" disabled title="默认智能体不可删除，请先将其他智能体设为默认">删除</button>
                </td>
              </tr>
            </template>
          </tbody>
        </table>
        <div class="ag-pager">
          <span>第 {{ total === 0 ? 0 : (page - 1) * PAGE_SIZE + 1 }}–{{ Math.min(page * PAGE_SIZE, total) }} 条，共 {{ total }} 条 · 第 {{ page }} / {{ pages }} 页</span>
          <div class="ag-pages">
            <button :disabled="page <= 1" @click="goPage(page - 1)">‹ 上一页</button>
            <button v-for="i in pages" :key="i" :class="{ on: i === page }" @click="goPage(i)">{{ i }}</button>
            <button :disabled="page >= pages" @click="goPage(page + 1)">下一页 ›</button>
          </div>
        </div>
      </div>
    </template>

    <!-- ===================== 详情页（新增 / 编辑） ===================== -->
    <template v-else>
      <div class="ag-detail-top">
        <button class="ag-back" type="button" @click="goList">← 返回列表</button>
        <div class="ag-detail-title">
          <h1>{{ isNew ? '新增智能体' : '编辑智能体' }}</h1>
          <span v-if="!isNew && editingIsDefault" class="ag-pill default">默认</span>
          <span class="sub">
            {{ isNew ? '填写人设、绑定设备并选择模型与语音方案' : (editingIsDefault ? '默认智能体不可删除，可将其他智能体设为默认后再删除' : (form.name || '')) }}
          </span>
        </div>
      </div>

      <div v-if="detailErr" class="ag-detail-err">{{ detailErr }}</div>

      <div v-if="detailLoading" class="ag-card ag-detail-card">
        <div class="ag-empty"><div class="big">◌</div>正在加载智能体详情…</div>
      </div>

      <div v-else class="ag-card ag-detail-card">
        <div class="ag-detail-body">
          <div class="ag-form-grid2">
            <!-- 左栏：人设与语音 -->
            <div class="col">
              <div class="sec">
                <div class="sec-t">基础信息</div>
                <div class="field">
                  <label>助手名称 <span class="req">*</span></label>
                  <input v-model="form.name" class="ag-input" placeholder="例如：小智" />
                </div>
                <div class="field">
                  <label>角色描述 <span class="hint">仅后台展示</span></label>
                  <input v-model="form.description" class="ag-input" placeholder="一句话描述这个智能体的用途" />
                </div>
              </div>

              <div class="sec">
                <div class="sec-t">角色模板 <span class="hint">点击填入示例人设</span></div>
                <div class="tpl-row">
                  <button v-for="t in templates" :key="t.name" class="tpl-btn" type="button" @click="applyTemplate(t)">{{ t.name }}</button>
                </div>
              </div>

              <div class="sec">
                <div class="field">
                  <label>角色介绍（System Prompt）</label>
                  <textarea
                    v-model="form.system_prompt"
                    class="ag-input ag-textarea"
                    rows="7"
                    placeholder="描述这个智能体的身份、性格与说话风格。留空则使用系统内置人设。"
                  ></textarea>
                  <div class="hint" style="margin-top: 4px">系统会在人设后自动附加当前日期和工具调用约定，无需重复书写。</div>
                </div>
                <div class="field">
                  <label>欢迎语</label>
                  <input v-model="form.greeting" class="ag-input" placeholder="设备接入后主动播报的一句话；留空不播报" />
                </div>
                <div class="field-row">
                  <div class="field">
                    <label>TTS 音色</label>
                    <input v-model="form.voice" class="ag-input" placeholder="留空用系统默认，如 zh-CN-XiaoxiaoNeural" />
                  </div>
                  <div class="field">
                    <label>唤醒词</label>
                    <input v-model="form.wake_word" class="ag-input" placeholder="展示用，实际由固件处理" />
                  </div>
                </div>
                <div class="field">
                  <label>记忆轮数</label>
                  <input v-model.number="form.memory_turns" class="ag-input" type="number" min="0" max="50" />
                  <div class="hint" style="margin-top: 4px">0 表示使用系统默认；每轮含一问一答。</div>
                </div>
              </div>
            </div>

            <!-- 右栏：设备绑定 + 模型与语音方案 + 功能 -->
            <div class="col">
              <div class="sec">
                <div class="sec-t">设备绑定 <span class="hint">可绑定多台未绑定设备</span></div>
                <div class="dev-picker">
                  <div class="dev-search">
                    <input v-model="devSearch" type="text" placeholder="搜索设备 ID / 板型 / 固件…" />
                  </div>
                  <template v-if="virtualDevices.length">
                    <div class="dev-group-t">
                      系统内置设备 <span class="n">{{ virtualDevices.length }}</span>
                      <span class="hint" style="font-weight: 400">客服对话挂靠，不可解绑或转移</span>
                    </div>
                    <label v-for="d in virtualDevices" :key="d.device_id" class="dev-row virtual" title="系统内置虚拟设备，始终归属当前默认智能体">
                      <input type="checkbox" :checked="editingIsDefault" disabled />
                      <span class="did">虚拟设备（客服对话）</span>
                      <span class="dmeta">
                        <template v-if="editingIsDefault">当前已绑定 · </template>
                        <template v-else>归属默认智能体「{{ defaultAgentName() }}」 · </template>{{ d.device_id }}
                      </span>
                    </label>
                  </template>
                  <div class="dev-group-t">
                    可绑定设备 <span class="n">{{ selectableDevices.length }}</span>
                    <span class="hint" style="font-weight: 400">未绑定，或已绑定到当前智能体</span>
                  </div>
                  <div class="dev-list-scroll">
                    <label v-for="d in selectableDevices" :key="d.device_id" class="dev-row">
                      <input type="checkbox" :checked="isSelected(d.device_id)" @change="toggleDevice(d.device_id)" />
                      <span class="did">{{ d.device_id }}</span>
                      <span class="dmeta">
                        <template v-if="isCurrentBound(d.device_id)">当前已绑定 · </template>{{ deviceMeta(d) }}
                      </span>
                    </label>
                    <div v-if="!selectableDevices.length" class="dev-empty">
                      {{ physicalBoundCount ? '没有可绑定的未绑定设备' : '暂无可绑定的实体设备，请先到「设备管理」完成验证码绑定' }}
                    </div>
                  </div>
                  <template v-if="otherDevices.length">
                    <div class="dev-group-t group-fold" @click="showOther = !showOther">
                      <span class="fold-arrow" :class="{ open: showOther }">▶</span>
                      已绑定到其他智能体 <span class="n">{{ otherDevices.length }}</span>
                      <span class="hint" style="font-weight: 400">需先在原智能体解绑</span>
                    </div>
                    <div v-if="showOther" class="dev-list-scroll">
                      <label v-for="d in otherDevices" :key="d.device_id" class="dev-row other" title="需先到原智能体解绑后才能分配">
                        <input type="checkbox" disabled />
                        <span class="did">{{ d.device_id }}</span>
                        <span class="dmeta">
                          <span class="tr-note">已绑定：{{ boundAgentName(deviceMap[d.device_id]) }} · 需先解绑</span>
                        </span>
                      </label>
                    </div>
                  </template>
                </div>
                <div v-if="selectedDevices.length" class="dev-selected-bar">
                  <span v-for="devId in selectedDevices" :key="devId" class="dev-chip">
                    {{ devId }}
                    <button type="button" title="取消选择" @click="removeSelected(devId)">×</button>
                  </span>
                </div>
                <div class="hint" style="margin-top: 6px">
                  已选 {{ selectedDevices.length }} 台。取消勾选即从当前智能体解绑；已绑定到其他智能体的设备需先到原智能体解绑。
                </div>
              </div>

              <div class="sec">
                <div class="sec-t">模型与语音方案</div>
                <div class="pick-box">
                  <div class="pick-row">
                    <span class="lab">LLM 渠道</span>
                    <span class="badge">本账号可选</span>
                  </div>
                  <select v-model="form.llm_channel" class="ag-input">
                    <option value="">本账号默认（LLM 配置列表的第一个渠道）</option>
                    <option v-for="c in llmChannels" :key="c.id" :value="c.id">{{ c.name }} · {{ c.model }}</option>
                  </select>
                  <div class="pick-note">选中的渠道会专门服务本智能体；留空则使用本账号 LLM 配置列表中的第一个渠道。</div>
                </div>
                <div class="pick-box">
                  <div class="pick-row">
                    <span class="lab">TTS 方案</span>
                    <span class="badge">引擎 / 模型</span>
                  </div>
                  <select v-model="form.tts_engine" class="ag-input">
                    <option value="">全局默认（语音合成当前引擎）</option>
                    <option v-for="e in ttsEngines" :key="e.id" :value="e.id">
                      {{ e.name || e.id }}<template v-if="e.note"> — {{ e.note }}</template>
                    </option>
                  </select>
                  <div class="pick-note">不同设备可同时用不同引擎，互不干扰；本地引擎首次使用需加载模型。</div>
                </div>
              </div>

              <div class="sec">
                <div class="sec-t">启用功能 <span class="hint">该智能体可使用的工具，默认全选</span></div>
                <div class="feature-grid">
                  <label class="feature-item all">
                    <input type="checkbox" :checked="allFeaturesChecked()" @change="toggleAllFeatures" />
                    <span>全选</span>
                  </label>
                  <label v-for="f in featureOptions" :key="f.id" class="feature-item">
                    <input type="checkbox" :checked="form.features.includes(f.id)" @change="toggleFeature(f.id)" />
                    <span>{{ f.name }}</span>
                    <span class="fid">{{ f.id }}</span>
                  </label>
                </div>
                <div class="hint" style="margin-top: 6px">未勾选的工具不会提供给模型，即使模型请求调用也会被拦截。全不选等价于全部启用。</div>
              </div>
            </div>
          </div>
        </div>
        <div class="ag-detail-foot">
          <template v-if="!isNew">
            <button class="ag-btn sm" type="button" :disabled="editingIsDefault || saving" @click="setDefaultInDetail">设为默认</button>
            <button class="ag-btn sm danger" type="button" :disabled="editingIsDefault || saving" :title="editingIsDefault ? '默认智能体不可删除' : ''" @click="removeInDetail">删除</button>
          </template>
          <span class="grow"></span>
          <span class="tip">{{ !isNew && editingIsDefault ? '默认智能体不可删除' : (isNew ? '保存后立即生效' : '修改后点击保存生效') }}</span>
          <button class="ag-btn" type="button" @click="goList">取消</button>
          <button class="ag-btn ag-pri" type="button" :disabled="saving || detailLoading" @click="save">
            {{ saving ? '保存中…' : (isNew ? '创建智能体' : '保存修改') }}
          </button>
        </div>
      </div>
    </template>

    <!-- 设备悬浮提示：显示全部已绑定设备 -->
    <Teleport to="body">
      <div
        v-if="devTip.show"
        class="ag-devtip"
        :style="{ left: devTip.left + 'px', top: devTip.top + 'px', width: devTip.width + 'px' }"
      >
        <div class="ag-devtip-h">{{ devTip.name }} · 已绑定 {{ devTip.devices.length }} 台设备</div>
        <div v-for="d in devTip.devices" :key="d" class="ag-devtip-row">{{ d }}</div>
      </div>
    </Teleport>

    <div v-if="toast" class="ag-toast" :class="{ err: toastErr }">{{ toast }}</div>
  </div>
</template>

<style scoped>
.agents-page { position: relative; }

/* 顶部 */
.ag-top { display: flex; align-items: flex-start; gap: 16px; margin-bottom: 16px; }
.ag-top-txt { flex: 1; min-width: 0; }
.ag-top h1, .ag-detail-title h1 { font-size: 19px; font-weight: 650; margin: 0; display: flex; align-items: center; gap: 9px; }
.ag-top p { color: var(--muted); font-size: 13px; margin: 5px 0 0; }
.ag-tag { font-size: 10.5px; padding: 2px 8px; border-radius: 10px; background: var(--brand-soft); color: var(--brand); font-weight: 500; }

/* 工具栏 */
.ag-toolbar { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; margin-bottom: 12px; }
.ag-search { position: relative; flex: 0 0 300px; }
.ag-search::before { content: "⌕"; position: absolute; left: 10px; top: 50%; transform: translateY(-50%); color: var(--muted); font-size: 15px; pointer-events: none; }
.ag-select { width: 160px; padding: 8px 10px; }
.ag-search input, .ag-select, .ag-input {
  border: 1px solid var(--line); border-radius: 8px; font-size: 13px; font-family: inherit;
  background: #fff; color: var(--ink); outline: none; transition: .15s;
}
.ag-search input { width: 100%; padding: 8px 10px 8px 30px; }
.ag-search input:focus, .ag-select:focus, .ag-input:focus { border-color: #93c5fd; box-shadow: 0 0 0 3px rgba(37, 99, 235, .1); }
.ag-grow { flex: 1; }
.ag-count { color: var(--muted); font-size: 12px; }

/* 按钮 */
.ag-btn {
  border: 1px solid var(--line); background: #fff; color: var(--ink); padding: 8px 14px;
  border-radius: 8px; cursor: pointer; font-size: 13px; font-family: inherit; transition: .15s;
  display: inline-flex; align-items: center; gap: 6px; white-space: nowrap;
}
.ag-btn:hover { border-color: #93c5fd; color: var(--brand); }
.ag-btn.ag-pri { background: var(--brand); color: #fff; border-color: var(--brand); font-weight: 600; }
.ag-btn.ag-pri:hover { background: #1d4ed8; border-color: #1d4ed8; color: #fff; }
.ag-btn.sm { padding: 5px 10px; font-size: 12px; border-radius: 6px; }
.ag-btn.danger { color: var(--err); }
.ag-btn.danger:hover { border-color: #fca5a5; background: #fff5f5; color: var(--err); }
.ag-btn:disabled { opacity: .45; cursor: not-allowed; }
.ag-btn:disabled:hover { border-color: var(--line); color: var(--ink); background: #fff; }
.ag-btn.ag-pri:disabled:hover { background: var(--brand); border-color: var(--brand); color: #fff; }

/* 表格卡片 */
.ag-card { background: #fff; border: 1px solid var(--line); border-radius: 10px; }
.ag-table-card { overflow: hidden; }
table.ag-table { width: 100%; border-collapse: collapse; font-size: 13px; }
.ag-table th {
  text-align: left; padding: 11px 14px; border-bottom: 1px solid var(--line);
  color: var(--muted); font-weight: 500; font-size: 12px; background: #fafbfc; white-space: nowrap;
}
.ag-table td { padding: 12px 14px; border-bottom: 1px solid #f1f3f7; vertical-align: middle; }
.ag-table tbody tr:last-child td { border-bottom: 0; }
.ag-table tbody tr:hover { background: #fafcff; }
.ag-table tbody tr.dim { opacity: .55; }
.ag-empty { padding: 40px 20px; text-align: center; color: var(--muted); font-size: 13px; }
.ag-empty .big { font-size: 26px; margin-bottom: 6px; opacity: .55; }
.small { font-size: 11.5px; color: var(--muted); }
.dim { color: var(--muted); }

.ag-agent-cell { display: flex; align-items: center; gap: 11px; min-width: 0; }
.ag-avatar {
  width: 36px; height: 36px; border-radius: 9px; flex-shrink: 0;
  display: flex; align-items: center; justify-content: center; font-size: 14px; font-weight: 600;
  background: var(--brand-soft); color: var(--brand);
}
.ag-avatar.t1 { background: #eef2ff; color: #4f46e5; }
.ag-avatar.t2 { background: #e9f7f5; color: #0d9488; }
.ag-avatar.t3 { background: #fdf3e3; color: #b45309; }
.ag-avatar.t4 { background: #fdf2f8; color: #db2777; }
.ag-agent-txt { min-width: 0; }
.ag-agent-name { font-weight: 600; display: flex; align-items: center; gap: 7px; }
.ag-agent-desc { color: var(--muted); font-size: 11.5px; margin-top: 1px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 280px; }

.ag-pill { display: inline-flex; align-items: center; gap: 4px; font-size: 11px; padding: 2px 8px; border-radius: 10px; white-space: nowrap; font-weight: 500; }
.ag-pill.on { background: #e7f8f1; color: var(--up); }
.ag-pill.default { background: #fef3c7; color: #b45309; }

.ag-cfg { display: flex; flex-direction: column; gap: 1px; }
.ag-cfg b { font-weight: 550; font-size: 12.5px; }
.ag-cfg span { font-size: 11.5px; color: var(--muted); }

.ag-dev-wrap { display: inline-block; max-width: 100%; }
.ag-dev-chips { display: flex; flex-wrap: wrap; gap: 5px; max-width: 230px; }
.ag-dev-chip {
  font-family: "SF Mono", Consolas, monospace; font-size: 10.5px; padding: 2px 6px;
  border-radius: 5px; background: #f3f4f6; color: #4b5563; border: 1px solid #e5e7eb;
}
.ag-dev-chip.more { background: var(--brand-soft); border-color: #dbeafe; color: var(--brand); }

.ag-op-cell { white-space: nowrap; }
.ag-link { border: 0; background: transparent; padding: 4px 6px; color: var(--brand); font-size: 12.5px; cursor: pointer; border-radius: 6px; font-family: inherit; }
.ag-link:hover { background: var(--brand-soft); }
.ag-link.danger { color: var(--err); }
.ag-link.danger:hover { background: #fef2f2; }
.ag-link:disabled { opacity: .4; cursor: not-allowed; }
.ag-link:disabled:hover { background: transparent; }

.ag-pager {
  display: flex; align-items: center; justify-content: space-between; gap: 12px;
  padding: 12px 14px; border-top: 1px solid var(--line); background: #fafbfc; font-size: 12px; color: var(--muted);
}
.ag-pages { display: flex; align-items: center; gap: 5px; }
.ag-pages button {
  min-width: 28px; height: 28px; padding: 0 8px; border-radius: 6px; border: 1px solid var(--line);
  background: #fff; color: var(--ink); font-size: 12px; cursor: pointer; font-family: inherit;
}
.ag-pages button:hover:not(:disabled) { border-color: #93c5fd; color: var(--brand); }
.ag-pages button.on { background: var(--brand); border-color: var(--brand); color: #fff; font-weight: 600; }
.ag-pages button:disabled { opacity: .4; cursor: not-allowed; }

/* 设备悬浮提示 */
.ag-devtip {
  position: fixed; z-index: 120; background: #111827; color: #f9fafb;
  border-radius: 8px; padding: 8px 10px; box-shadow: 0 12px 32px rgba(15, 23, 42, .28);
  font-size: 11.5px; pointer-events: none;
}
.ag-devtip-h { font-weight: 600; margin-bottom: 4px; color: #e5e7eb; }
.ag-devtip-row {
  font-family: "SF Mono", Consolas, monospace; line-height: 1.7; color: #fff;
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
}

/* 详情页 */
.ag-detail-top { display: flex; align-items: center; gap: 14px; margin-bottom: 14px; flex-wrap: wrap; }
.ag-back {
  border: 1px solid var(--line); background: #fff; color: var(--ink); padding: 7px 12px;
  border-radius: 8px; cursor: pointer; font-size: 12.5px; font-family: inherit; transition: .15s;
}
.ag-back:hover { border-color: #93c5fd; color: var(--brand); }
.ag-detail-title { flex: 1; min-width: 0; display: flex; align-items: center; gap: 9px; flex-wrap: wrap; }
.ag-detail-title .sub { font-size: 12px; color: var(--muted); }
.ag-detail-err { background: #fef2f2; border: 1px solid #fecaca; color: #b91c1c; border-radius: 8px; padding: 9px 12px; font-size: 12.5px; margin-bottom: 12px; }
.ag-detail-card { overflow: hidden; }
.ag-detail-body { padding: 20px 22px; }
.ag-detail-foot {
  display: flex; align-items: center; gap: 8px; padding: 12px 20px;
  border-top: 1px solid var(--line); background: #fafbfc;
}
.ag-detail-foot .grow { flex: 1; }
.ag-detail-foot .tip { font-size: 11.5px; color: var(--muted); }

.ag-form-grid2 { display: grid; grid-template-columns: 1.12fr .88fr; gap: 26px; align-items: start; }
.ag-form-grid2 .col { min-width: 0; }
.sec { margin-bottom: 18px; }
.sec:last-child { margin-bottom: 0; }
.sec-t { font-size: 11.5px; font-weight: 650; color: var(--muted); letter-spacing: .3px; margin-bottom: 8px; display: flex; align-items: center; gap: 6px; }
.sec-t .hint { font-weight: 400; color: #9ca3af; font-size: 11px; letter-spacing: 0; }
.field { margin-bottom: 12px; }
.field:last-child { margin-bottom: 0; }
.field > label { display: block; font-size: 12.5px; font-weight: 600; color: #374151; margin-bottom: 5px; }
.field .hint, .hint { font-size: 11px; color: #9ca3af; font-weight: 400; }
.field-row { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
.req { color: var(--err); }
.ag-input { width: 100%; padding: 8px 10px; }
.ag-textarea { resize: vertical; line-height: 1.6; }

.tpl-row { display: flex; flex-wrap: wrap; gap: 6px; }
.tpl-btn { border: 1px solid var(--line); background: #fff; color: var(--brand); padding: 4px 10px; border-radius: 6px; font-size: 11.5px; cursor: pointer; font-family: inherit; }
.tpl-btn:hover { background: var(--brand-soft); }

.feature-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 7px; }
.feature-item {
  display: flex; align-items: center; gap: 7px; padding: 7px 9px; cursor: pointer;
  border: 1px solid var(--line); border-radius: 7px; background: #fff; font-size: 12.5px; transition: .12s; margin: 0;
}
.feature-item:hover { border-color: #93c5fd; }
.feature-item input[type="checkbox"] { width: 14px; height: 14px; accent-color: var(--brand); flex-shrink: 0; margin: 0; }
.feature-item .fid { margin-left: auto; color: var(--muted); font-size: 10.5px; font-family: "SF Mono", Consolas, monospace; }
.feature-item.all { background: #f8fafc; font-weight: 600; }

/* 模型选择卡片 */
.pick-box { border: 1px solid var(--line); border-radius: 9px; padding: 12px; background: #fafbfc; }
.pick-box + .pick-box { margin-top: 10px; }
.pick-row { display: flex; align-items: center; gap: 8px; margin-bottom: 8px; }
.pick-row .lab { font-size: 12.5px; font-weight: 600; color: #374151; }
.pick-row .badge { margin-left: auto; font-size: 10.5px; padding: 2px 7px; border-radius: 9px; background: #e9f7f5; color: #0d9488; }
.pick-note { margin-top: 6px; font-size: 11px; color: var(--muted); line-height: 1.5; }

/* 设备选择 */
.dev-picker { border: 1px solid var(--line); border-radius: 9px; overflow: hidden; background: #fff; }
.dev-search { padding: 8px; border-bottom: 1px solid #f1f3f7; background: #fafbfc; }
.dev-search input { width: 100%; padding: 6px 9px; font-size: 12px; border: 1px solid var(--line); border-radius: 7px; background: #fff; color: var(--ink); outline: none; font-family: inherit; }
.dev-search input:focus { border-color: #93c5fd; }
.dev-group-t {
  padding: 7px 10px; font-size: 10.5px; font-weight: 650; color: var(--muted); letter-spacing: .3px;
  background: #fcfcfd; border-bottom: 1px solid #f1f3f7; display: flex; align-items: center; gap: 6px;
}
.dev-group-t .n { font-weight: 500; color: var(--muted); }
.dev-group-t .hint { font-size: 10.5px; }
.dev-row {
  display: flex; align-items: center; gap: 8px; padding: 8px 10px; border-bottom: 1px solid #f1f3f7;
  cursor: pointer; font-size: 12px; margin: 0;
}
.dev-row:last-child { border-bottom: 0; }
.dev-row:hover { background: #f8fafc; }
.dev-row input[type="checkbox"] { width: 14px; height: 14px; accent-color: var(--brand); flex-shrink: 0; margin: 0; }
.dev-row .did { font-family: "SF Mono", Consolas, monospace; font-weight: 600; }
.dev-row .dmeta { margin-left: auto; color: var(--muted); font-size: 10.5px; text-align: right; }
.dev-list-scroll { max-height: 170px; overflow-y: auto; }
.dev-selected-bar { display: flex; flex-wrap: wrap; gap: 5px; margin-top: 8px; }
.dev-chip {
  display: inline-flex; align-items: center; gap: 4px; font-family: "SF Mono", Consolas, monospace; font-size: 10.5px;
  padding: 2px 4px 2px 7px; border-radius: 5px; background: var(--brand-soft); color: var(--brand); border: 1px solid #dbeafe;
}
.dev-chip button { border: 0; background: transparent; color: inherit; cursor: pointer; font-size: 12px; line-height: 1; padding: 0 2px; opacity: .7; font-family: inherit; }
.dev-chip button:hover { opacity: 1; }
.dev-empty { padding: 14px 12px; color: var(--muted); font-size: 12px; text-align: center; }
.group-fold { cursor: pointer; user-select: none; }
.group-fold:hover { color: var(--muted); }
.fold-arrow { display: inline-block; transition: transform .15s; font-size: 9px; }
.fold-arrow.open { transform: rotate(90deg); }
.tr-note { font-size: 10.5px; color: var(--warn); }
.dev-row.other { background: #fffdf8; cursor: not-allowed; }
.dev-row.other:hover { background: #fffdf8; }
.dev-row.other .did { color: #7c2d12; }
.dev-row.virtual { background: #faf8ff; cursor: default; }
.dev-row.virtual:hover { background: #faf8ff; }
.dev-row.virtual .did { font-family: inherit; color: #5b21b6; }
.dev-row.virtual input[type="checkbox"] { accent-color: #7c3aed; opacity: .85; }
.ag-dev-chip.virtual { background: #f5f3ff; color: #6d28d9; border-color: #ddd6fe; font-family: inherit; }

/* toast */
.ag-toast {
  position: fixed; left: 50%; bottom: 28px; transform: translateX(-50%);
  background: #111827; color: #fff; padding: 10px 16px; border-radius: 9px; font-size: 13px;
  z-index: 90; box-shadow: 0 10px 30px rgba(0, 0, 0, .2);
}
.ag-toast.err { background: #b91c1c; }

@media (max-width: 1080px) {
  .ag-form-grid2 { grid-template-columns: 1fr; }
}
@media (max-width: 760px) {
  .ag-search { flex: 1 1 100%; }
  .ag-agent-desc { max-width: 180px; }
  .ag-pager { flex-direction: column; align-items: flex-start; }
}
</style>
