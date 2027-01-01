<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  MAlert,
  MButton,
  MCard,
  MChip,
  MDialog,
  MDivider,
  MEmptyState,
  MIcon,
  MProgressBar,
  MTable,
  MTabs,
  useToast,
} from '@m3ui-vue/m3ui-vue'
import StatusChip from '../components/StatusChip.vue'
import LogView from '../components/LogView.vue'
import { api, ApiError, openLogStream } from '../api'
import type { Artifact, Job, JobLog } from '../types'
import { fmtBytes, fmtDuration, fmtRelative, fmtTime, shortId } from '../format'
import { canWrite, state } from '../store'

const route = useRoute()
const router = useRouter()
const toast = useToast()
const id = computed(() => route.params.id as string)

const job = ref<Job | null>(null)
const recipe = ref<{ id: string; name: string; version: string } | null>(null)
const pipeline = ref<{ id: string; name: string } | null>(null)
const runner = ref<{ id: string; name: string } | null>(null)
const artifacts = ref<Artifact[]>([])
const lines = shallowRef<JobLog[]>([])
const loading = ref(true)
const error = ref('')
const cancelling = ref(false)
const confirmDelete = ref(false)
const deleting = ref(false)
const tab = ref('logs')
const live = ref(false)
const streamDone = ref(false)
const rerunning = ref(false)

const MAX_LOG_LINES = 2000
const totalLines = ref(0)
let maxSeq = 0
let pendingLines: JobLog[] = []
let flushTimer: number | undefined
let closeStream: (() => void) | null = null
let statusTimer: number | undefined

function flushLines() {
  flushTimer = undefined
  if (!pendingLines.length) return
  const batch = pendingLines
  pendingLines = []
  const next = lines.value.concat(batch)
  if (next.length > MAX_LOG_LINES) {
    lines.value = next.slice(-MAX_LOG_LINES)
  } else {
    lines.value = next
  }
}

const terminal = computed(() => {
  const s = job.value?.status
  return !!s && ['success', 'failed', 'cancelled', 'timeout', 'lost'].includes(s)
})

const active = computed(() => !!job.value && !terminal.value)

const currentStage = computed(() => {
  const last = [...lines.value].reverse().find((l) => l.stage)
  return last?.stage ?? ''
})

async function loadJob() {
  try {
    const resp = await api.get<{
      job: Job
      recipe?: { id: string; name: string; version: string }
      pipeline?: { id: string; name: string }
      runner?: { id: string; name: string }
      artifacts?: Artifact[]
    }>('/api/v1/jobs/' + id.value)
    job.value = resp.job
    recipe.value = resp.recipe ?? null
    pipeline.value = resp.pipeline ?? null
    runner.value = resp.runner ?? null
    artifacts.value = resp.artifacts ?? []
    error.value = ''
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    loading.value = false
  }
}

function startStream() {
  closeStream?.()
  streamDone.value = false
  live.value = true
  const lastSeq = lines.value.length ? lines.value[lines.value.length - 1].seq : 0
  closeStream = openLogStream(id.value, lastSeq, {
    onLine(line) {
      if (line.seq) {
        if (line.seq <= maxSeq) return
        maxSeq = line.seq
      }
      totalLines.value++
      pendingLines.push(line)
      if (flushTimer === undefined) {
        flushTimer = window.setTimeout(flushLines, 150)
      }
    },
    onEnd() {
      if (flushTimer !== undefined) {
        window.clearTimeout(flushTimer)
        flushLines()
      }
      live.value = false
      streamDone.value = true
      loadJob()
    },
    onError() {
      /* automatic reconnect inside openLogStream */
    },
  })
}

onMounted(async () => {
  await loadJob()
  startStream()
  statusTimer = window.setInterval(() => {
    if (active.value) loadJob()
  }, 4000)
})

onUnmounted(() => {
  closeStream?.()
  window.clearInterval(statusTimer)
  if (flushTimer !== undefined) window.clearTimeout(flushTimer)
})

watch(terminal, (done) => {
  if (done && !streamDone.value) {
    // The server closes the stream after replaying the final lines.
  }
})

async function cancel() {
  cancelling.value = true
  try {
    await api.post(`/api/v1/jobs/${id.value}/cancel`)
    toast.success('Cancel requested — the runner stops the container at its next heartbeat.')
    await loadJob()
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : String(err))
  } finally {
    cancelling.value = false
  }
}

async function rerun() {
  if (!pipeline.value) return
  rerunning.value = true
  try {
    const resp = await api.post<{ job: { id: string } }>(`/api/v1/pipelines/${pipeline.value.id}/run`)
    router.push('/jobs/' + resp.job.id)
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : String(err))
  } finally {
    rerunning.value = false
  }
}

async function remove() {
  deleting.value = true
  try {
    await api.del(`/api/v1/jobs/${id.value}`)
    confirmDelete.value = false
    toast.success('Build deleted')
    router.push('/jobs')
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : String(err))
  } finally {
    deleting.value = false
  }
}

const artifactRows = computed<Record<string, unknown>[]>(() =>
  artifacts.value.map((a) => ({ ...a })),
)
const artifactColumns = [
  { key: 'path', label: 'Path' },
  { key: 'size', label: 'Size', width: '110px', align: 'right' as const },
  { key: 'sha256', label: 'SHA256', width: '180px' },
  { key: 'created_at', label: 'Uploaded', width: '170px' },
]

function copy(text: string) {
  navigator.clipboard?.writeText(text).then(
    () => toast.success('Copied to clipboard'),
    () => toast.error('Clipboard is unavailable'),
  )
}

const paramEntries = computed(() => Object.entries(job.value?.params ?? {}))
const envEntries = computed(() => Object.entries(job.value?.env ?? {}))
</script>

<template>
  <div class="page">
    <div class="page-header">
      <div class="min-w-0">
        <div class="row">
          <h1 class="page-title mono text-xl">{{ shortId(id, 12) }}</h1>
          <StatusChip v-if="job" :status="job.status" dot />
          <MChip v-if="job?.attempt && job.attempt > 1" icon="replay">attempt {{ job.attempt }}</MChip>
        </div>
        <p class="muted mt-1 text-sm">
          <span v-if="recipe">{{ recipe.name }} {{ recipe.version }}</span>
          <span v-if="pipeline"> · {{ pipeline.name }}</span>
          <span v-if="runner"> · {{ runner.name }}</span>
          <span> · created {{ fmtRelative(job?.created_at) }}</span>
        </p>
      </div>
      <div class="row">
        <MButton variant="text" icon="arrow_back" to="/jobs">Builds</MButton>
        <MButton
          v-if="pipeline && canWrite(state.user?.role)"
          variant="outlined"
          icon="replay"
          :loading="rerunning"
          @click="rerun"
        >
          Rebuild
        </MButton>
        <MButton
          v-if="active && canWrite(state.user?.role)"
          variant="filled"
          color="error"
          icon="stop_circle"
          :loading="cancelling"
          @click="cancel"
        >
          Cancel
        </MButton>
        <MButton
          v-if="terminal && canWrite(state.user?.role)"
          variant="outlined"
          color="error"
          icon="delete"
          @click="confirmDelete = true"
        >
          Delete
        </MButton>
      </div>
    </div>

    <MAlert v-if="error" type="error" :title="error" closeable class="mb-4" @close="error = ''" />
    <MAlert v-if="job?.error_msg" type="error" title="Build failed" class="mb-4">{{ job.error_msg }}</MAlert>

    <MProgressBar
      v-if="active"
      indeterminate
      :label="`Building — ${currentStage || job?.status}`"
      class="mb-4"
    />

    <div class="grid gap-4 lg:grid-cols-[1fr_320px]">
      <MCard variant="outlined">
        <template #default>
          <MTabs
            v-model="tab"
            :tabs="[
              { value: 'logs', label: 'Logs', icon: 'terminal' },
              { value: 'artifacts', label: `Artifacts (${artifacts.length})`, icon: 'inventory_2' },
              { value: 'details', label: 'Details', icon: 'info' },
            ]"
          />
          <div v-if="tab === 'logs'" class="mt-3 stack">
            <div class="row justify-between">
              <div class="row text-sm">
                <span class="inline-flex items-center gap-1.5">
                  <span
                    class="h-2 w-2 rounded-full"
                    :class="live ? 'animate-pulse bg-success' : 'bg-outline'"
                  />
                  {{ live ? 'Live' : terminal ? 'Finished' : 'Reconnecting…' }}
                </span>
                <span class="muted">{{ totalLines || lines.length }} lines<span v-if="totalLines > lines.length"> (keeping last {{ lines.length }})</span></span>
              </div>
              <div class="row">
                <MButton
                  variant="text"
                  icon="download"
                  :href="`/api/v1/jobs/${id}/logs/download`"
                  target="_blank"
                >
                  Download
                </MButton>
                <MButton variant="text" icon="refresh" @click="startStream">Reconnect</MButton>
              </div>
            </div>
            <LogView :lines="lines" :live="live" />
          </div>

          <div v-else-if="tab === 'artifacts'" class="mt-3">
            <MTable
              v-if="artifactRows.length"
              :columns="artifactColumns"
              :rows="artifactRows"
              row-key="id"
              :per-page="50"
            >
              <template #cell-path="{ row }">
                <a
                  class="mono text-sm text-primary hover:underline"
                  :href="`/api/v1/artifacts/${row.id}/download`"
                >
                  {{ row.path }}
                </a>
              </template>
              <template #cell-size="{ row }">
                <span class="text-sm">{{ fmtBytes(Number(row.size)) }}</span>
              </template>
              <template #cell-sha256="{ row }">
                <button
                  class="mono text-xs text-on-surface-variant hover:underline"
                  title="Copy checksum"
                  @click="copy(String(row.sha256))"
                >
                  {{ String(row.sha256).slice(0, 16) }}…
                </button>
              </template>
              <template #cell-created_at="{ row }">
                <span class="text-sm">{{ fmtTime(String(row.created_at)) }}</span>
              </template>
            </MTable>
            <MEmptyState
              v-else
              icon="inventory_2"
              title="No artifacts"
              description="This build did not produce files matching the pipeline's artifact globs."
            />
          </div>

          <div v-else class="mt-3 stack">
            <div class="grid gap-4 sm:grid-cols-2">
              <div>
                <div class="text-xs uppercase tracking-wide text-on-surface-variant">Status</div>
                <div class="mt-1 flex items-center gap-2">
                  <StatusChip v-if="job" :status="job.status" />
                  <span v-if="job?.error_msg" class="text-sm text-error">{{ job.error_msg }}</span>
                </div>
              </div>
              <div>
                <div class="text-xs uppercase tracking-wide text-on-surface-variant">Duration</div>
                <div class="mt-1">{{ fmtDuration(job?.duration_seconds) }}</div>
              </div>
              <div>
                <div class="text-xs uppercase tracking-wide text-on-surface-variant">Started</div>
                <div class="mt-1">{{ fmtTime(job?.started_at) }}</div>
              </div>
              <div>
                <div class="text-xs uppercase tracking-wide text-on-surface-variant">Finished</div>
                <div class="mt-1">{{ fmtTime(job?.finished_at) }}</div>
              </div>
            </div>

            <MDivider />
            <div>
              <div class="mb-2 text-sm font-medium">Parameters</div>
              <div v-if="paramEntries.length" class="flex flex-wrap gap-2">
                <MChip v-for="[k, v] in paramEntries" :key="k" :icon="k === 'image' ? 'deployed_code' : 'tune'">
                  {{ k }}={{ v }}
                </MChip>
              </div>
              <span v-else class="muted text-sm">None</span>
            </div>
            <div>
              <div class="mb-2 text-sm font-medium">Environment</div>
              <div v-if="envEntries.length" class="flex flex-wrap gap-2">
                <MChip v-for="[k, v] in envEntries" :key="k" icon="key">{{ k }}={{ v }}</MChip>
              </div>
              <span v-else class="muted text-sm">None</span>
            </div>
          </div>
        </template>
      </MCard>

      <div class="stack">
        <MCard variant="filled" title="Timeline">
          <template #default>
            <ol class="stack text-sm">
              <li class="flex items-start gap-3">
                <MIcon name="schedule" :size="18" class="mt-0.5 text-primary" />
                <div>
                  <div>Queued</div>
                  <div class="muted text-xs">{{ fmtTime(job?.created_at) }}</div>
                </div>
              </li>
              <li v-if="job?.started_at" class="flex items-start gap-3">
                <MIcon name="play_circle" :size="18" class="mt-0.5 text-primary" />
                <div>
                  <div>Started{{ runner ? ` on ${runner.name}` : '' }}</div>
                  <div class="muted text-xs">{{ fmtTime(job.started_at) }}</div>
                </div>
              </li>
              <li v-if="job?.finished_at" class="flex items-start gap-3">
                <MIcon name="flag" :size="18" class="mt-0.5 text-primary" />
                <div>
                  <div>Finished — {{ job.status }}</div>
                  <div class="muted text-xs">{{ fmtTime(job.finished_at) }}</div>
                </div>
              </li>
            </ol>
          </template>
        </MCard>

        <MCard variant="outlined" title="Recipe">
          <template #default>
            <div v-if="recipe" class="stack text-sm">
              <div class="flex items-center justify-between">
                <span class="muted">Name</span>
                <span class="mono">{{ recipe.name }}</span>
              </div>
              <div class="flex items-center justify-between">
                <span class="muted">Version</span>
                <span class="mono">{{ recipe.version }}</span>
              </div>
              <MButton variant="tonal" icon="description" :to="`/recipes/${recipe.id}`">Open recipe</MButton>
            </div>
            <span v-else class="muted text-sm">Recipe no longer available</span>
          </template>
        </MCard>
      </div>
    </div>

    <MDialog :model-value="confirmDelete" title="Delete build?" @update:model-value="confirmDelete = false">
      <p class="text-sm">
        Delete build <strong class="mono">{{ shortId(id, 12) }}</strong> along with its logs and artifacts? This cannot
        be undone.
      </p>
      <template #actions>
        <MButton variant="text" @click="confirmDelete = false">Cancel</MButton>
        <MButton variant="filled" color="error" :loading="deleting" @click="remove">Delete</MButton>
      </template>
    </MDialog>
  </div>
</template>
