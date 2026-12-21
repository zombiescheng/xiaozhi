<script setup>
import { ref, computed, watch, nextTick } from 'vue'
import TextChatView from '../views/TextChatView.vue'
import { state } from '../textchat'

// 全局客服入口：任意页面右下角图标，点击打开/隐藏对话弹窗。
// 连接由 textchat.js 全局单例维护，默认自动连接，与弹窗开关无关。

const open = ref(false)
const chatRef = ref(null)
const unread = ref(0)
let lastSeen = 0

const hasUnread = computed(() => !open.value && unread.value > 0)

function toggle() {
  open.value = !open.value
}

function close() {
  open.value = false
}

// 关闭期间收到新回复则显示未读小红点。
watch(
  () => state.messages.length,
  (len) => {
    if (open.value) { lastSeen = len; return }
    const last = state.messages[len - 1]
    if (last && last.role === 'assistant' && len > lastSeen) unread.value++
  },
)

watch(open, (v) => {
  if (v) {
    unread.value = 0
    lastSeen = state.messages.length
    nextTick(() => chatRef.value?.focusInput?.())
  }
})
</script>

<template>
  <div class="chat-widget">
    <transition name="pop">
      <div v-if="open" class="chat-panel">
        <div class="panel-head">
          <span>在线客服 · 小智</span>
          <button type="button" class="head-close" title="关闭" @click="close">×</button>
        </div>
        <div class="panel-body">
          <TextChatView ref="chatRef" />
        </div>
      </div>
    </transition>

    <button type="button" class="fab" :class="{ active: open }" :title="open ? '收起对话' : '打开在线客服'" @click="toggle">
      <span v-if="open" class="fab-icon">×</span>
      <span v-else class="fab-icon">💬</span>
      <i v-if="hasUnread" class="badge">{{ unread > 9 ? '9+' : unread }}</i>
    </button>
  </div>
</template>

<style scoped>
.chat-widget { position: fixed; right: 22px; bottom: 22px; z-index: 9999; font-family: inherit; }
.fab { position: relative; width: 56px; height: 56px; margin-left: auto; border: none; border-radius: 50%; background: var(--brand); color: #fff; cursor: pointer; box-shadow: 0 6px 20px rgba(0,0,0,.22); display: flex; align-items: center; justify-content: center; transition: transform .15s, box-shadow .15s; }
.fab:hover { transform: translateY(-2px); box-shadow: 0 9px 24px rgba(0,0,0,.28); }
.fab.active { background: #475569; }
.fab-icon { font-size: 24px; line-height: 1; }
.badge { position: absolute; top: -2px; right: -2px; min-width: 18px; height: 18px; padding: 0 4px; border-radius: 9px; background: #ef4444; color: #fff; font-size: 11px; font-style: normal; display: flex; align-items: center; justify-content: center; border: 2px solid #fff; }
.chat-panel { width: 360px; height: 520px; max-height: calc(100vh - 110px); background: #fff; border-radius: 14px; box-shadow: 0 12px 40px rgba(0,0,0,.24); overflow: hidden; display: flex; flex-direction: column; margin-bottom: 14px; border: 1px solid var(--line); }
.panel-head { display: flex; align-items: center; justify-content: space-between; padding: 12px 16px; background: var(--brand); color: #fff; font-size: 14px; font-weight: 600; }
.head-close { background: transparent; border: none; color: #fff; font-size: 20px; line-height: 1; cursor: pointer; opacity: .9; }
.head-close:hover { opacity: 1; }
.panel-body { flex: 1; min-height: 0; }
.pop-enter-active, .pop-leave-active { transition: opacity .18s, transform .18s; transform-origin: bottom right; }
.pop-enter-from, .pop-leave-to { opacity: 0; transform: scale(.94) translateY(10px); }

@media (max-width: 480px) {
  .chat-panel { width: calc(100vw - 32px); height: 70vh; }
  .chat-widget { right: 14px; bottom: 14px; }
}
</style>
