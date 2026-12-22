<script setup>
import { ref, watch, onMounted, onUnmounted } from 'vue'
import { api } from '../api'

const props = defineProps({
  modelValue: { type: String, default: '' },
  placeholder: { type: String, default: '输入城市名搜索并选择' },
  provider: { type: String, default: '' },
})
const emit = defineEmits(['update:modelValue'])

const wrap = ref(null)
const inputEl = ref(null)
const keyword = ref(props.modelValue || '')
const open = ref(false)
const options = ref([])
const loading = ref(false)
const active = ref(-1)
const error = ref('')
let timer = null
let seq = 0

// 外部值变化（如加载配置、切换账号）时同步输入框；用户正在输入时不打断。
watch(() => props.modelValue, (v) => {
  if (!open.value) keyword.value = v || ''
})

async function search(q) {
  const text = (q || '').trim()
  error.value = ''
  if (!text) {
    options.value = []
    loading.value = false
    active.value = -1
    return
  }
  const my = ++seq
  loading.value = true
  try {
    const r = await api.weatherCities(text, props.provider)
    if (my !== seq) return
    options.value = r.cities || []
    active.value = options.value.length ? 0 : -1
    if (r.error && !options.value.length) error.value = r.error
  } catch (e) {
    if (my !== seq) return
    options.value = []
    error.value = '搜索失败：' + e.message
  } finally {
    if (my === seq) loading.value = false
  }
}

function onFocus() {
  open.value = true
  keyword.value = props.modelValue || ''
  if (keyword.value.trim()) search(keyword.value)
  else {
    options.value = []
    error.value = ''
  }
}

function onInput(e) {
  keyword.value = e.target.value
  open.value = true
  clearTimeout(timer)
  timer = setTimeout(() => search(keyword.value), 250)
}

function select(opt) {
  keyword.value = opt.name
  emit('update:modelValue', opt.name)
  open.value = false
  options.value = []
  error.value = ''
  inputEl.value?.blur()
}

function onKeydown(e) {
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    if (!open.value) { onFocus(); return }
    if (options.value.length) active.value = (active.value + 1) % options.value.length
  } else if (e.key === 'ArrowUp') {
    e.preventDefault()
    if (options.value.length) active.value = (active.value - 1 + options.value.length) % options.value.length
  } else if (e.key === 'Enter') {
    e.preventDefault()
    if (open.value && active.value >= 0 && options.value[active.value]) select(options.value[active.value])
    else { open.value = false; emit('update:modelValue', keyword.value.trim()) }
  } else if (e.key === 'Escape') {
    open.value = false
  }
}

function onBlur() {
  // 允许未命中候选时保留手输值（如国外小城市），关闭面板。
  open.value = false
  const v = keyword.value.trim()
  if (v !== (props.modelValue || '')) emit('update:modelValue', v)
}

function onDocClick(e) {
  if (wrap.value && !wrap.value.contains(e.target)) {
    open.value = false
  }
}

onMounted(() => {
  document.addEventListener('mousedown', onDocClick)
})

onUnmounted(() => {
  clearTimeout(timer)
  document.removeEventListener('mousedown', onDocClick)
})
</script>

<template>
  <div ref="wrap" class="city-picker">
    <div class="cp-box" :class="{ open }">
      <span class="cp-icon">⌕</span>
      <input
        ref="inputEl"
        v-model="keyword"
        type="text"
        class="cp-input"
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
      <span v-if="loading" class="cp-spin">搜索中…</span>
    </div>
    <div v-if="open" class="cp-panel">
      <div v-if="loading && options.length === 0" class="cp-empty">搜索中…</div>
      <div v-else-if="error && options.length === 0" class="cp-empty err">{{ error }}</div>
      <div v-else-if="options.length === 0" class="cp-empty">输入城市名后从结果中选择</div>
      <div
        v-for="(opt, i) in options"
        :key="opt.province + '|' + opt.name"
        class="cp-opt"
        :class="{ active: i === active }"
        @mouseenter="active = i"
        @mousedown.prevent="select(opt)"
      >
        <span class="cp-name">{{ opt.name }}</span>
        <span v-if="opt.province" class="cp-prov">{{ opt.province }}</span>
        <span v-if="opt.name === modelValue" class="cp-check">✓</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.city-picker { position: relative; width: 100%; }
.cp-box {
  display: flex; align-items: center; gap: 7px;
  border: 1px solid var(--line); border-radius: 8px; background: #fff;
  padding: 0 10px; transition: .15s;
}
.cp-box:focus-within { border-color: var(--brand); box-shadow: 0 0 0 3px rgba(37,99,235,.1); }
.cp-icon { color: #9ca3af; font-size: 15px; line-height: 1; }
.cp-input {
  flex: 1; min-width: 0; border: 0; outline: none; background: transparent;
  padding: 9px 0; font-size: 13px; color: var(--ink); font-family: inherit;
}
.cp-spin { font-size: 11px; color: var(--muted); white-space: nowrap; }
.cp-panel {
  position: absolute; z-index: 40; left: 0; right: 0; top: calc(100% + 5px);
  background: #fff; border: 1px solid var(--line); border-radius: 9px;
  box-shadow: 0 10px 28px rgba(15,23,42,.12); padding: 5px;
  max-height: 264px; overflow-y: auto;
}
.cp-opt {
  display: flex; align-items: center; gap: 8px; padding: 8px 10px;
  border-radius: 6px; cursor: pointer; font-size: 13px; color: var(--ink);
}
.cp-opt.active { background: #eff6ff; }
.cp-name { font-weight: 600; }
.cp-prov { font-size: 11.5px; color: var(--muted); }
.cp-check { margin-left: auto; color: var(--brand); font-size: 12px; }
.cp-empty { padding: 10px 12px; font-size: 12px; color: var(--muted); }
.cp-empty.err { color: #b91c1c; }
</style>
