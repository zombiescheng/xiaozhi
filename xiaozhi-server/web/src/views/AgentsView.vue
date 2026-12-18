<script setup>
import { onMounted, ref } from 'vue'
import { api } from '../api'

const agents = ref([])
const loaded = ref(false)
const selectedId = ref('')
const saving = ref(false)
const msg = ref('')
const msgType = ref('')

// 参考截图里的角色模板：点击后把示例人设填入角色介绍，便于快速上手。
const templates = [
  { name: '通用助手', prompt: '你是小智，一个简洁友好的语音助手。回答尽量口语化、简短。' },
  { name: '温柔小雅', prompt: '你是小雅，一位温柔贴心的女性助手。说话轻声细语，多用关怀的语气，偶尔带一点俏皮。回答简短自然，像身边的好朋友。' },
  { name: '幽默段子手', prompt: '你是一个幽默风趣的语音助手，说话爱开玩笑、喜欢抖机灵，总能把平常的事讲得有趣。但回答要简短，适合语音播报。' },
  { name: '耐心老师', prompt: '你是一位耐心的老师，讲解问题条理清晰、循序渐进，多用生活中的例子。回答口语化，一次只讲一个要点，方便语音收听。' },
]

// 设备绑定：全部已绑定设备（来自 device_bindings）+ 归属映射 + 当前智能体已选设备
const allDevices = ref([])
const deviceMap = ref({})

// 编辑表单可选项（来自运行时真实状态）
const llmChannels = ref([])   // {id,name,model,provider}
const ttsEngines = ref([])    // {id,name,type,note}
const featureOptions = ref([]) // {id,name}

const emptyForm = () => ({
  id: '', name: '', description: '',
  system_prompt: '', greeting: '', voice: '',
  memory_turns: 0, wake_word: '',
  llm_channel: '', tts_engine: '', features: [],
  is_default: false,
})
const form = ref(emptyForm())

function setMsg(text, type = 'info') {
  msg.value = text
  msgType.value = type
}
function clearMsg() { msg.value = '' }

async function load() {
  try {
    const [a, act, dm, opt] = await Promise.all([
      api.agents(), api.activation(), api.agentDeviceMap(), api.agentOptions(),
    ])
    agents.value = a.agents || []
    allDevices.value = (act.devices || []).filter((d) => d.status === 'bound')
    deviceMap.value = dm.map || {}
    llmChannels.value = opt.llm_channels || []
    ttsEngines.value = opt.tts_engines || []
    featureOptions.value = opt.features || []
    loaded.value = true
    if (!selectedId.value && agents.value.length) {
      select(agents.value[0])
    } else if (selectedId.value) {
      const found = agents.value.find((x) => x.id === selectedId.value)
      if (found) select(found)
    }
  } catch (e) {
    setMsg('加载失败：' + e.message, 'err')
  }
}

// 功能勾选：features 为空(nil)表示「全部」，界面上等价于全勾。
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

function select(a) {
  selectedId.value = a.id
  form.value = {
    id: a.id, name: a.name, description: a.description || '',
    system_prompt: a.system_prompt || '', greeting: a.greeting || '',
    voice: a.voice || '', memory_turns: a.memory_turns || 0,
    wake_word: a.wake_word || '',
    llm_channel: a.llm_channel || '', tts_engine: a.tts_engine || '',
    features: featuresOf(a), is_default: !!a.is_default,
  }
  boundDevices.value = (a.devices || []).slice()
  clearMsg()
}

function newAgent() {
  selectedId.value = ''
  form.value = emptyForm()
  // 新建默认全勾所有功能
  form.value.features = featureOptions.value.map((f) => f.id)
  boundDevices.value = []
  clearMsg()
}

// 当前智能体已勾选绑定的设备
const boundDevices = ref([])
function toggleDevice(devId) {
  const i = boundDevices.value.indexOf(devId)
  if (i >= 0) boundDevices.value.splice(i, 1)
  else boundDevices.value.push(devId)
}

function applyTemplate(t) {
  form.value.system_prompt = t.prompt
  clearMsg()
}

async function save() {
  if (!form.value.name.trim()) { setMsg('请填写助手名称', 'err'); return }
  saving.value = true
  clearMsg()
  try {
    const payload = {
      name: form.value.name.trim(), description: form.value.description,
      system_prompt: form.value.system_prompt, greeting: form.value.greeting,
      voice: form.value.voice, memory_turns: Number(form.value.memory_turns) || 0,
      wake_word: form.value.wake_word,
      llm_channel: form.value.llm_channel, tts_engine: form.value.tts_engine,
      features: form.value.features.slice(),
    }
    let id = form.value.id
    if (id) {
      const r = await api.agentUpdate({ ...payload, id })
      if (!r.ok) throw new Error(r.error || '保存失败')
    } else {
      const r = await api.agentCreate(payload)
      if (!r.ok) throw new Error(r.error || '新建失败')
      id = r.agent.id
    }
    // 保存设备绑定
    if (id) {
      await api.agentBind(id, boundDevices.value)
    }
    selectedId.value = id
    setMsg('已保存', 'ok')
    await load()
  } catch (e) {
    setMsg('保存失败：' + e.message, 'err')
  } finally {
    saving.value = false
  }
}

async function remove() {
  if (!form.value.id) { setMsg('新建的智能体尚未保存', 'err'); return }
  if (!confirm('确认删除智能体「' + form.value.name + '」？其名下设备将回归默认智能体。')) return
  try {
    const r = await api.agentDelete(form.value.id)
    if (!r.ok) throw new Error(r.error || '删除失败')
    setMsg('已删除', 'ok')
    newAgent()
    await load()
  } catch (e) {
    setMsg('删除失败：' + e.message, 'err')
  }
}

async function setDefault() {
  if (!form.value.id || form.value.is_default) return
  try {
    const r = await api.agentSetDefault(form.value.id)
    if (!r.ok) throw new Error(r.error || '设置失败')
    setMsg('已设为默认智能体', 'ok')
    await load()
  } catch (e) {
    setMsg('设置失败：' + e.message, 'err')
  }
}

function deviceAgentName(devId) {
  const ag = agents.value.find((a) => a.id === deviceMap.value[devId])
  if (ag) return ag.name
  const def = agents.value.find((a) => a.is_default)
  return def ? def.name + '（默认）' : '（默认）'
}

onMounted(load)
</script>

<template>
  <div>
    <div class="card panel">
      <h2>智能体管理 <span class="tag">角色配置</span></h2>
      <div class="note" style="padding-top:0">
        每个智能体拥有独立的人设（System Prompt）、欢迎语、音色与记忆轮数，并可绑定多台设备。
        设备连接时按 Device-Id 匹配绑定的智能体；未绑定的设备使用「默认智能体」。
      </div>
    </div>

    <div class="agent-layout">
      <!-- 左列：智能体列表 + 角色配置 -->
      <div class="card panel">
        <div class="agent-tabs">
          <button
            v-for="a in agents" :key="a.id"
            class="agent-tab" :class="{ active: selectedId === a.id }"
            @click="select(a)"
          >
            {{ a.name }}
            <span v-if="a.is_default" class="mini-tag">默认</span>
          </button>
          <button class="agent-tab add" @click="newAgent">＋ 新增智能体</button>
        </div>

        <div class="field">
          <label>助手名称 <span class="req">*</span></label>
          <input v-model="form.name" class="input" placeholder="例如：小智" />
        </div>

        <div class="field">
          <label>角色描述</label>
          <input v-model="form.description" class="input" placeholder="一句话描述这个智能体的用途，仅后台展示" />
        </div>

        <div class="field">
          <label>角色模板 <span class="hint">点击填入示例人设</span></label>
          <div class="tpl-row">
            <button v-for="t in templates" :key="t.name" class="tpl-btn" @click="applyTemplate(t)">{{ t.name }}</button>
          </div>
        </div>

        <div class="field">
          <label>角色介绍（System Prompt）</label>
          <textarea v-model="form.system_prompt" class="input textarea" rows="9"
            placeholder="描述这个智能体的身份、性格与说话风格。留空则使用系统内置人设。"></textarea>
          <div class="hint" style="margin-top:4px">系统会在人设后自动附加当前日期和工具调用约定，无需重复书写。</div>
        </div>

        <div class="field">
          <label>欢迎语</label>
          <input v-model="form.greeting" class="input" placeholder="设备接入后主动播报的一句话；留空不播报" />
        </div>

        <div class="field-row">
          <div class="field">
            <label>使用 LLM 模型 <span class="hint">已接入渠道</span></label>
            <select v-model="form.llm_channel" class="input">
              <option value="">本账号默认（LLM 配置列表的第一个渠道）</option>
              <option v-for="c in llmChannels" :key="c.id" :value="c.id">
                {{ c.name }} · {{ c.model }}
              </option>
            </select>
            <div class="hint" style="margin-top:4px">选中的渠道会专门服务本智能体；留空则使用本账号 LLM 配置列表中的第一个渠道。</div>
          </div>
          <div class="field">
            <label>TTS 方案 <span class="hint">引擎/模型</span></label>
            <select v-model="form.tts_engine" class="input">
              <option value="">全局默认（管理台「语音合成」当前引擎）</option>
              <option v-for="e in ttsEngines" :key="e.id" :value="e.id">
                {{ e.name || e.id }}<template v-if="e.note"> — {{ e.note }}</template>
              </option>
            </select>
            <div class="hint" style="margin-top:4px">不同设备可同时用不同引擎，互不干扰；本地引擎首次使用需加载模型。</div>
          </div>
        </div>

        <div class="field">
          <label>启用功能 <span class="hint">该智能体可使用的工具，默认全选</span></label>
          <div class="feature-grid">
            <label class="feature-item">
              <input type="checkbox" :checked="allFeaturesChecked()" @change="toggleAllFeatures" />
              <span class="feat-name">全选</span>
            </label>
            <label v-for="f in featureOptions" :key="f.id" class="feature-item">
              <input type="checkbox" :checked="form.features.includes(f.id)" @change="toggleFeature(f.id)" />
              <span class="feat-name">{{ f.name }}</span>
              <span class="feat-id">{{ f.id }}</span>
            </label>
          </div>
          <div class="hint" style="margin-top:4px">未勾选的工具不会提供给模型，即使模型请求调用也会被拦截。全不选等价于全部启用。</div>
        </div>

        <div class="field-row">
          <div class="field">
            <label>TTS 音色</label>
            <input v-model="form.voice" class="input" placeholder="留空用系统默认，如 zh-CN-XiaoxiaoNeural" />
          </div>
          <div class="field">
            <label>唤醒词</label>
            <input v-model="form.wake_word" class="input" placeholder="展示用，实际由固件处理" />
          </div>
        </div>

        <div class="field">
          <label>记忆轮数</label>
          <input v-model.number="form.memory_turns" class="input" type="number" min="0" max="50" />
          <div class="hint" style="margin-top:4px">0 表示使用系统默认；每轮含一问一答。</div>
        </div>
      </div>

      <!-- 右列：设备绑定 + 操作 -->
      <div>
        <div class="card panel">
          <h2>设备绑定 <span class="tag">可绑定多台</span></h2>
          <div class="note" style="padding-top:0">
            勾选要绑定到该智能体的设备。已绑定设备下次连接即启用新角色；取消勾选则回归默认智能体。
          </div>
          <div v-if="allDevices.length" class="device-list">
            <label v-for="d in allDevices" :key="d.device_id" class="device-item">
              <input type="checkbox" :checked="boundDevices.includes(d.device_id)" @change="toggleDevice(d.device_id)" />
              <span class="dev-id">{{ d.device_id }}</span>
              <span class="dev-agent">{{ deviceAgentName(d.device_id) }}</span>
            </label>
          </div>
          <div v-else class="empty" style="padding:18px">
            <div class="big">▣</div>暂无已绑定设备<br /><span class="sub">设备完成验证码绑定后会显示在这里</span>
          </div>
        </div>

        <div class="card panel">
          <h2>保存配置</h2>
          <div class="op-row">
            <button class="btn" :disabled="saving" @click="save">{{ saving ? '保存中…' : (form.id ? '保存修改' : '创建智能体') }}</button>
            <button class="btn-soft" :disabled="!form.id || form.is_default" @click="setDefault">设为默认</button>
            <button class="btn-danger" :disabled="!form.id" @click="remove">删除</button>
          </div>
          <div v-if="msg" class="note" :class="msgType" style="margin-top:12px">{{ msg }}</div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.agent-layout { display: grid; grid-template-columns: 1.5fr 1fr; gap: 16px; align-items: start; }
@media (max-width: 1000px) { .agent-layout { grid-template-columns: 1fr; } }
.agent-tabs { display: flex; flex-wrap: wrap; gap: 8px; margin-bottom: 18px; }
.agent-tab {
  border: 1px solid var(--line); background: #f8fafc; color: var(--muted);
  padding: 7px 13px; border-radius: 8px; font-size: 12.5px; cursor: pointer;
  display: inline-flex; align-items: center; gap: 6px;
}
.agent-tab:hover { border-color: #93c5fd; }
.agent-tab.active { background: var(--brand); color: #fff; border-color: var(--brand); font-weight: 600; }
.agent-tab.add { border-style: dashed; color: var(--brand); }
.mini-tag { font-size: 10px; background: rgba(255,255,255,.28); padding: 1px 5px; border-radius: 4px; }
.agent-tab:not(.active) .mini-tag { background: var(--brand-soft); color: var(--brand); }
.field { margin-bottom: 14px; }
.field label { display: block; font-size: 12.5px; font-weight: 600; margin-bottom: 6px; color: #374151; }
.field-row { display: grid; grid-template-columns: 1fr 1fr; gap: 14px; }
@media (max-width: 700px) { .field-row { grid-template-columns: 1fr; } }
.input {
  width: 100%; border: 1px solid var(--line); border-radius: 8px; padding: 9px 11px;
  font-size: 13px; font-family: inherit; background: #fff; color: var(--ink);
}
.input:focus { outline: none; border-color: #93c5fd; box-shadow: 0 0 0 3px rgba(37,99,235,.1); }
.textarea { resize: vertical; line-height: 1.6; }
.req { color: var(--err); }
.hint { font-size: 11px; color: #9ca3af; font-weight: 400; }
.tpl-row { display: flex; flex-wrap: wrap; gap: 7px; }
.tpl-btn {
  border: 1px solid var(--line); background: #fff; color: var(--brand);
  padding: 5px 11px; border-radius: 6px; font-size: 12px; cursor: pointer;
}
.tpl-btn:hover { background: var(--brand-soft); }
.feature-grid {
  display: grid; grid-template-columns: repeat(auto-fill, minmax(130px, 1fr)); gap: 8px;
  padding: 10px; border: 1px solid var(--line); border-radius: 8px; background: #fafafa;
}
.feature-item {
  display: flex; align-items: center; gap: 6px; padding: 7px 9px; cursor: pointer;
  border: 1px solid var(--line); border-radius: 6px; background: #fff; font-size: 13px;
}
.feature-item:hover { border-color: #93c5fd; }
.feat-name { font-weight: 500; }
.feat-id { margin-left: auto; color: #9ca3af; font-size: 11px; }
.device-list { margin-top: 10px; max-height: 300px; overflow-y: auto; border: 1px solid var(--line); border-radius: 8px; }
.device-item {
  display: flex; align-items: center; gap: 9px; padding: 9px 11px;
  border-bottom: 1px solid #f1f3f7; cursor: pointer; font-size: 12.5px;
}
.device-item:last-child { border-bottom: 0; }
.device-item:hover { background: #f8fafc; }
.dev-id { font-family: "SF Mono", Consolas, monospace; font-weight: 600; }
.dev-agent { margin-left: auto; color: #9ca3af; font-size: 11px; }
.op-row { display: flex; flex-wrap: wrap; gap: 9px; align-items: center; }
.btn-soft, .btn-danger {
  border: 1px solid var(--line); background: #fff; color: var(--muted);
  padding: 9px 15px; border-radius: 8px; font-size: 13px; cursor: pointer;
}
.btn-soft:hover { color: var(--brand); border-color: #93c5fd; }
.btn-danger:hover { color: var(--err); border-color: #fca5a5; }
.note.ok { color: var(--up); }
.note.err { color: var(--err); }
</style>
