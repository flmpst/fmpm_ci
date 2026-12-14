<script setup lang="ts">
import { computed } from 'vue'
import { jobTone, jobLabel } from '../format'

const props = defineProps<{ status: string; label?: string; dot?: boolean }>()

const tone = computed(() => jobTone(props.status))
const classes = computed(() => {
  switch (tone.value) {
    case 'success':
      return 'bg-success-container text-on-success-container'
    case 'error':
      return 'bg-error-container text-on-error-container'
    case 'warning':
      return 'bg-warning-container text-on-warning-container'
    case 'info':
      return 'bg-primary-container text-on-primary-container'
    default:
      return 'bg-surface-container-highest text-on-surface-variant'
  }
})
const dotClass = computed(() => {
  switch (tone.value) {
    case 'success':
      return 'bg-success'
    case 'error':
      return 'bg-error'
    case 'warning':
      return 'bg-warning'
    case 'info':
      return 'bg-primary'
    default:
      return 'bg-outline'
  }
})
</script>

<template>
  <span
    class="inline-flex items-center gap-1.5 rounded-full px-2.5 py-0.5 text-xs font-medium whitespace-nowrap"
    :class="classes"
  >
    <span v-if="dot" class="h-1.5 w-1.5 rounded-full" :class="dotClass" />
    {{ label ?? jobLabel(status) }}
  </span>
</template>
