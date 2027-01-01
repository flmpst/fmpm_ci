<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import type { JobLog } from '../types'
import { fmtClock } from '../format'

const DEFAULT_TAIL = 400

const props = defineProps<{ lines: JobLog[]; live?: boolean }>()
const box = ref<HTMLElement | null>(null)
const pinned = ref(true)
const showAll = ref(false)
let scrollQueued = false

const truncated = computed(() => !showAll.value && props.lines.length > DEFAULT_TAIL)
const visibleLines = computed(() =>
  truncated.value ? props.lines.slice(-DEFAULT_TAIL) : props.lines,
)

function onScroll() {
  const el = box.value
  if (!el) return
  pinned.value = el.scrollHeight - el.scrollTop - el.clientHeight < 60
}

function scheduleScrollBottom() {
  if (!pinned.value || scrollQueued) return
  scrollQueued = true
  requestAnimationFrame(async () => {
    scrollQueued = false
    await nextTick()
    const el = box.value
    if (el && pinned.value) el.scrollTop = el.scrollHeight
  })
}

watch(() => props.lines.length, scheduleScrollBottom)
</script>

<template>
  <div ref="box" class="log-view" @scroll="onScroll">
    <div v-if="lines.length === 0" class="px-4 py-6 text-center text-sm text-gray-400">
      No output yet<span v-if="live"> — waiting for the runner…</span>
    </div>
    <div
      v-if="truncated"
      class="flex items-center justify-between gap-2 border-b border-gray-700/60 bg-black/30 px-3 py-1.5 text-xs text-gray-300"
    >
      <span>Showing last {{ DEFAULT_TAIL }} of {{ lines.length }} loaded lines (use Download for full log)</span>
      <button type="button" class="text-blue-300 hover:underline" @click="showAll = true">Show all</button>
    </div>
    <div v-for="(l, i) in visibleLines" :key="l.seq || i" v-memo="[l.seq, l.stage, l.level, l.line]" class="log-line" :class="l.level">
      <span class="log-ts">{{ fmtClock(l.ts) }}</span>
      <span class="log-stage">{{ l.stage }}</span>
      <span class="log-text">{{ l.line }}</span>
    </div>
  </div>
</template>
