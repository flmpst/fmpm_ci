<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'
import type { JobLog } from '../types'
import { fmtClock } from '../format'

const props = defineProps<{ lines: JobLog[]; live?: boolean }>()
const box = ref<HTMLElement | null>(null)
const pinned = ref(true)

function onScroll() {
  const el = box.value
  if (!el) return
  pinned.value = el.scrollHeight - el.scrollTop - el.clientHeight < 60
}

watch(
  () => props.lines.length,
  async () => {
    if (!pinned.value) return
    await nextTick()
    const el = box.value
    if (el) el.scrollTop = el.scrollHeight
  },
)
</script>

<template>
  <div ref="box" class="log-view" @scroll="onScroll">
    <div v-if="lines.length === 0" class="px-4 py-6 text-center text-sm text-gray-400">
      No output yet<span v-if="live"> — waiting for the runner…</span>
    </div>
    <div v-for="(l, i) in lines" :key="l.seq || i" class="log-line" :class="l.level">
      <span class="log-ts">{{ fmtClock(l.ts) }}</span>
      <span class="log-stage">{{ l.stage }}</span>
      <span class="log-text">{{ l.line }}</span>
    </div>
  </div>
</template>
