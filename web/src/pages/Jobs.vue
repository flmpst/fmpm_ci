<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import {
  MAlert,
  MButton,
  MCard,
  MDialog,
  MEmptyState,
  MIconButton,
  MSelect,
  MTable,
  useToast,
} from '@m3ui-vue/m3ui-vue'
import StatusChip from '../components/StatusChip.vue'
import { api, ApiError } from '../api'
import type { Job, Pipeline } from '../types'
import { fmtDuration, fmtRelative, shortId } from '../format'
import { canWrite, state } from '../store'

const router = useRouter()
const toast = useToast()
const jobs = ref<Job[]>([])
const pipelines = ref<Pipeline[]>([])
const status = ref('')
const loading = ref(true)
const error = ref('')
const toDelete = ref<Job | null>(null)
const deleting = ref(false)
let timer: number | undefined

const terminalStates = new Set(['success', 'failed', 'cancelled', 'timeout', 'lost'])
function isTerminal(s: string) {
  return terminalStates.has(s)
}

const statusOptions = [
  { label: 'All states', value: '' },
  ...['queued', 'assigned', 'preparing', 'running', 'uploading', 'success', 'failed', 'cancelled', 'timeout', 'lost'].map(
    (s) => ({ label: s, value: s }),
  ),
]

const pipelineName = computed(() => {
  const map: Record<string, string> = {}
  for (const p of pipelines.value) map[p.id] = p.name
  return map
})

const rows = computed<Record<string, unknown>[]>(() =>
  jobs.value.map((j) => ({
    id: j.id,
    status: j.status,
    pipeline: pipelineName.value[j.pipeline_id] ?? j.params?.recipe_name ?? shortId(j.pipeline_id),
    attempt: j.attempt,
    runner: j.runner_id ? shortId(j.runner_id) : '—',
    created_at: j.created_at,
    duration: j.duration_seconds,
    raw: j,
  })),
)

const columns = [
  { key: 'status', label: 'Status', width: '130px', priority: 1 },
  { key: 'pipeline', label: 'Pipeline', priority: 2 },
  { key: 'attempt', label: 'Attempt', width: '90px', align: 'center' as const },
  { key: 'runner', label: 'Runner', width: '120px' },
  { key: 'created_at', label: 'Created', width: '150px' },
  { key: 'duration', label: 'Duration', width: '110px', align: 'right' as const },
]

async function load(showSpinner = false) {
  if (showSpinner) loading.value = true
  try {
    const qs = status.value ? `?status=${encodeURIComponent(status.value)}&limit=200` : '?limit=200'
    const [j, p] = await Promise.all([
      api.get<{ jobs: Job[] }>('/api/v1/jobs' + qs),
      pipelines.value.length ? Promise.resolve({ pipelines: pipelines.value }) : api.get<{ pipelines: Pipeline[] }>('/api/v1/pipelines'),
    ])
    jobs.value = j.jobs ?? []
    pipelines.value = p.pipelines ?? []
    error.value = ''
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  load(true)
  timer = window.setInterval(() => load(false), 5000)
})
onUnmounted(() => window.clearInterval(timer))

async function onStatusChange() {
  await load(true)
}

async function remove() {
  if (!toDelete.value) return
  deleting.value = true
  try {
    await api.del('/api/v1/jobs/' + toDelete.value.id)
    toDelete.value = null
    toast.success('Build deleted')
    await load(false)
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    deleting.value = false
  }
}
</script>

<template>
  <div class="page">
    <div class="page-header">
      <div>
        <h1 class="page-title">Builds</h1>
        <p class="muted mt-1 text-sm">Every job in the queue, on a runner, or finished.</p>
      </div>
      <div class="row">
        <MSelect v-model="status" :options="statusOptions" label="State" class="min-w-44" @update:model-value="onStatusChange" />
        <MButton variant="outlined" icon="refresh" :loading="loading" @click="load(true)">Refresh</MButton>
      </div>
    </div>

    <MAlert v-if="error" type="error" :title="error" closeable class="mb-4" @close="error = ''" />

    <MCard variant="outlined">
      <MTable
        mobile-layout="priority"
        v-if="rows.length"
        :columns="columns"
        :rows="rows"
        row-key="id"
        :loading="loading"
        @row-click="(row) => router.push('/jobs/' + String(row.id))"
      >
        <template #cell-status="{ row }">
          <StatusChip :status="String(row.status)" dot />
        </template>
        <template #cell-created_at="{ row }">
          <span class="text-sm">{{ fmtRelative(String(row.created_at)) }}</span>
        </template>
        <template #cell-duration="{ row }">
          <span class="text-sm">{{ fmtDuration(Number(row.duration)) }}</span>
        </template>
        <template #cell-runner="{ row }">
          <span class="mono text-xs">{{ row.runner }}</span>
        </template>
        <template #row-actions="{ row }">
          <MIconButton
            icon="description"
            label="View logs"
            @click.stop="router.push('/jobs/' + String(row.id))"
          />
          <MIconButton
            v-if="isTerminal(String(row.status)) && canWrite(state.user?.role)"
            icon="delete"
            label="Delete"
            @click.stop="toDelete = row.raw as Job"
          />
        </template>
      </MTable>
      <MEmptyState
        v-else-if="!loading"
        icon="build"
        title="No builds"
        description="Trigger a pipeline to see it here."
      >
        <template #actions>
          <MButton variant="tonal" icon="route" to="/pipelines">Go to pipelines</MButton>
        </template>
      </MEmptyState>
    </MCard>

    <MDialog :model-value="Boolean(toDelete)" title="Delete build?" @update:model-value="toDelete = null">
      <p class="text-sm">
        Delete build <strong class="mono">{{ toDelete ? shortId(toDelete.id, 12) : '' }}</strong> along with its logs
        and artifacts? This cannot be undone.
      </p>
      <template #actions>
        <MButton variant="text" @click="toDelete = null">Cancel</MButton>
        <MButton variant="filled" color="error" :loading="deleting" @click="remove">Delete</MButton>
      </template>
    </MDialog>
  </div>
</template>
