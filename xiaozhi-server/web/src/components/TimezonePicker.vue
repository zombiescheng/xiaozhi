<script setup>
import { ref, computed, watch, onMounted, onUnmounted } from 'vue'

const props = defineProps({
  modelValue: { type: String, default: '' },
  placeholder: { type: String, default: '搜索时区，如 北京、上海、东京、UTC' },
})
const emit = defineEmits(['update:modelValue'])

// 常用 IANA 时区（报时与 Open-Meteo 预报共用，需填标准 IANA 名称）。
const ZONES = [
  { value: 'Asia/Shanghai', label: '北京 / 上海（中国标准时间）', sub: 'Asia/Shanghai · UTC+8' },
  { value: 'Asia/Hong_Kong', label: '中国香港', sub: 'Asia/Hong_Kong · UTC+8' },
  { value: 'Asia/Macau', label: '中国澳门', sub: 'Asia/Macau · UTC+8' },
  { value: 'Asia/Taipei', label: '中国台北', sub: 'Asia/Taipei · UTC+8' },
  { value: 'Asia/Tokyo', label: '东京（日本）', sub: 'Asia/Tokyo · UTC+9' },
  { value: 'Asia/Seoul', label: '首尔（韩国）', sub: 'Asia/Seoul · UTC+9' },
  { value: 'Asia/Singapore', label: '新加坡', sub: 'Asia/Singapore · UTC+8' },
  { value: 'Asia/Bangkok', label: '曼谷（泰国）', sub: 'Asia/Bangkok · UTC+7' },
  { value: 'Asia/Kolkata', label: '新德里 / 孟买（印度）', sub: 'Asia/Kolkata · UTC+5:30' },
  { value: 'Asia/Dubai', label: '迪拜（阿联酋）', sub: 'Asia/Dubai · UTC+4' },
  { value: 'Europe/Moscow', label: '莫斯科（俄罗斯）', sub: 'Europe/Moscow · UTC+3' },
  { value: 'Europe/London', label: '伦敦（英国）', sub: 'Europe/London · UTC+0/+1' },
  { value: 'Europe/Paris', label: '巴黎（法国）', sub: 'Europe/Paris · UTC+1/+2' },
  { value: 'Europe/Berlin', label: '柏林（德国）', sub: 'Europe/Berlin · UTC+1/+2' },
  { value: 'America/New_York', label: '纽约（美国东部）', sub: 'America/New_York · UTC-5/-4' },
  { value: 'America/Chicago', label: '芝加哥（美国中部）', sub: 'America/Chicago · UTC-6/-5' },
  { value: 'America/Los_Angeles', label: '洛杉矶（美国西部）', sub: 'America/Los_Angeles · UTC-8/-7' },
  { value: 'America/Toronto', label: '多伦多（加拿大）', sub: 'America/Toronto · UTC-5/-4' },
  { value: 'America/Sao_Paulo', label: '圣保罗（巴西）', sub: 'America/Sao_Paulo · UTC-3' },
  { value: 'Australia/Sydney', label: '悉尼（澳大利亚）', sub: 'Australia/Sydney · UTC+10/+11' },
  { value: 'Pacific/Auckland', label: '奥克兰（新西兰）', sub: 'Pacific/Auckland · UTC+12/+13' },
  { value: 'UTC', label: 'UTC 协调世界时', sub: 'UTC · UTC+0' },
]

const wrap = ref(null)
const inputEl = ref(null)
const keyword = ref(props.modelValue || '')
const open = ref(false)
const active = ref(-1)

const filtered = computed(() => {
  const k = keyword.value.trim().toLowerCase()
  if (!k) return ZONES
  return ZONES.filter(z =>
    z.value.toLowerCase().includes(k) ||
    z.label.toLowerCase().includes(k) ||
    z.sub.toLowerCase().includes(k)
  )
})

watch(() => props.modelValue, (v) => {
  if (!open.value) keyword.value = v || ''
})

function onFocus() {
  open.value = true
  keyword.value = props.modelValue || ''
  active.value = Math.max(0, filtered.value.findIndex(z => z.value === props.modelValue))
}

function onInput(e) {
  keyword.value = e.target.value
  open.value = true
  active.value = filtered.value.length ? 0 : -1
}

function select(opt) {
  keyword.value = opt.value
  emit('update:modelValue', opt.value)
  open.value = false
  inputEl.value?.blur()
}

function onKeydown(e) {
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    if (!open.value) { onFocus(); return }
    if (filtered.value.length) active.value = (active.value + 1) % filtered.value.length
  } else if (e.key === 'ArrowUp') {
    e.preventDefault()
    if (filtered.value.length) active.value = (active.value - 1 + filtered.value.length) % filtered.value.length
  } else if (e.key === 'Enter') {
    e.preventDefault()
    if (open.value && active.value >= 0 && filtered.value[active.value]) select(filtered.value[active.value])
    else { open.value = false; emit('update:modelValue', keyword.value.trim()) }
  } else if (e.key === 'Escape') {
    open.value = false
  }
}

function onBlur() {
  open.value = false
  // 未选中候选时保留手输值（允许输入列表外的合法 IANA 时区）
  const v = keyword.value.trim()
  if (v !== (props.modelValue || '')) emit('update:modelValue', v)
}

function onDocClick(e) {
  if (wrap.value && !wrap.value.contains(e.target)) open.value = false
}

onMounted(() => document.addEventListener('mousedown', onDocClick))
onUnmounted(() => document.removeEventListener('mousedown', onDocClick))
</script>

<template>
  <div ref="wrap" class="tz-picker">
    <div class="tp-box" :class="{ open }">
      <span class="tp-icon">◷</span>
      <input
        ref="inputEl"
        v-model="keyword"
        type="text"
        class="tp-input"
        :placeholder="placeholder"
        autocomplete="off"
        spellcheck="false"
        role="combobox"
        :aria-expanded="open"
        @focus="onFocus"
        @input="onInput"
        @keydown="onKeydown"
        @blur="onBlur"
      />
    </div>
    <div v-if="open" class="tp-panel">
      <div v-if="filtered.length === 0" class="tp-empty">未找到匹配时区，可直接回车使用手动输入的值</div>
      <div
        v-for="(opt, i) in filtered"
        :key="opt.value"
        class="tp-opt"
        :class="{ active: i === active }"
        @mouseenter="active = i"
        @mousedown.prevent="select(opt)"
      >
        <div class="tp-main">
          <span class="tp-label">{{ opt.label }}</span>
          <span class="tp-sub">{{ opt.sub }}</span>
        </div>
        <span v-if="opt.value === modelValue" class="tp-check">✓</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.tz-picker { position: relative; width: 100%; }
.tp-box {
  display: flex; align-items: center; gap: 7px;
  border: 1px solid var(--line); border-radius: 8px; background: #fff;
  padding: 0 10px; transition: .15s;
}
.tp-box:focus-within { border-color: var(--brand); box-shadow: 0 0 0 3px rgba(37,99,235,.1); }
.tp-icon { color: #9ca3af; font-size: 14px; line-height: 1; }
.tp-input {
  flex: 1; min-width: 0; border: 0; outline: none; background: transparent;
  padding: 9px 0; font-size: 13px; color: var(--ink);
  font-family: "SF Mono", Consolas, monospace;
}
.tp-panel {
  position: absolute; z-index: 40; left: 0; right: 0; top: calc(100% + 5px);
  background: #fff; border: 1px solid var(--line); border-radius: 9px;
  box-shadow: 0 10px 28px rgba(15,23,42,.12); padding: 5px;
  max-height: 264px; overflow-y: auto;
}
.tp-opt {
  display: flex; align-items: center; gap: 8px; padding: 8px 10px;
  border-radius: 6px; cursor: pointer;
}
.tp-opt.active { background: #eff6ff; }
.tp-main { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.tp-label { font-size: 13px; color: var(--ink); }
.tp-sub { font-size: 11px; color: var(--muted); font-family: "SF Mono", Consolas, monospace; }
.tp-check { margin-left: auto; color: var(--brand); font-size: 12px; }
.tp-empty { padding: 10px 12px; font-size: 12px; color: var(--muted); line-height: 1.5; }
</style>
