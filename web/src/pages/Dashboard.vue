<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import {
  MButton,
  MCard,
  MEmptyState,
  MIcon,
  MIconButton,
  MProgressBar,
  MTable,
  MTopAppBar,
} from '@m3ui-vue/m3ui-vue'
import StatusChip from '../components/StatusChip.vue'
import { api } from '../api'
import type { DashboardData, Job } from '../types'
import { fmtDuration, fmtRelative, shortId } from '../format'

const router = useRouter()
const data = ref<DashboardData | null>(null)
const loading = ref(true)
const error = ref('')
let timer: number | undefined

async function load() {
  try {
    data.value = await api.get<DashboardData>('/api/v1/dashboard')
    error.value = ''
  } catch (err) {
    error.value = String(err)
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  load()
  timer = window.setInterval(load, 5000)
})
onUnmounted(() => window.clearInterval(timer))

const counts = computed(() => data.value?.jobs.counts ?? {})
const rows = computed<Record<string, unknown>[]>(
  () =>
    (data.value?.recent_jobs ?? []).map((j: Job) => ({
      id: j.id,
      status: j.status,
      pipeline: j.params?.recipe_name ?? shortId(j.pipeline_id),
      attempt: j.attempt,
      created_at: j.created_at,
      duration: j.duration_seconds,
    })) ?? [],
)
const columns = [
  { key: 'status', label: 'Status', width: '130px', priority: 1 },
  { key: 'pipeline', label: 'Recipe', priority: 2 },
  { key: 'attempt', label: 'Attempt', width: '90px', align: 'center' as const },
  { key: 'created_at', label: 'Created', width: '150px' },
  { key: 'duration', label: 'Duration', width: '120px', align: 'right' as const },
]

function statusCell(row: Record<string, unknown>) {
  return String(row.status ?? '')
}
function open(row: Record<string, unknown>) {
  router.push('/jobs/' + String(row.id))
}

const stats = computed(() => [
  {
    label: 'Runners online',
    value: `${data.value?.runners.online ?? 0}/${data.value?.runners.total ?? 0}`,
    icon: 'dns',
    tone: 'text-primary',
  },
  { label: 'Queued jobs', value: String(data.value?.jobs.queue ?? 0), icon: 'hourglass_top', tone: 'text-tertiary' },
  { label: 'Running jobs', value: String(data.value?.jobs.running ?? 0), icon: 'precision_manufacturing', tone: 'text-primary' },
  {
    label: 'Success rate',
    value: `${Math.round(data.value?.jobs.success_rate ?? 0)}%`,
    icon: 'task_alt',
    tone: 'text-success',
  },
])
</script>

<template>
  <div class="page">
    <div class="page-header">
      <div>
        <h1 class="page-title">Dashboard</h1>
        <p class="muted mt-1 text-sm">Control plane overview. Refreshes every five seconds.</p>
      </div>
      <div class="row">
        <MButton variant="outlined" icon="route" to="/pipelines">Pipelines</MButton>
        <MButton variant="filled" icon="add" to="/recipes/new">New recipe</MButton>
      </div>
    </div>

    <div class="stack">
      <div class="grid-cards">
        <MCard v-for="s in stats" :key="s.label" variant="filled">
          <div class="flex items-center justify-between gap-3">
            <div>
              <div class="text-sm text-on-surface-variant">{{ s.label }}</div>
              <div class="mt-1 text-3xl font-medium">{{ s.value }}</div>
            </div>
            <MIcon :name="s.icon" :size="34" :class="s.tone" />
          </div>
        </MCard>
      </div>

      <div class="grid gap-4 lg:grid-cols-3">
        <MCard class="lg:col-span-2" variant="outlined" title="Recent builds">
          <template #default>
            <MTable
        mobile-layout="priority"
              v-if="rows.length"
              :columns="columns"
              :rows="rows"
              row-key="id"
              :per-page="10"
              @row-click="open"
            >
              <template #cell-status="{ row }">
                <StatusChip :status="statusCell(row)" dot />
              </template>
              <template #cell-pipeline="{ row }">
                <span class="mono text-sm">{{ row.pipeline }}</span>
              </template>
              <template #cell-created_at="{ row }">
                <span class="text-sm">{{ fmtRelative(String(row.created_at)) }}</span>
              </template>
              <template #cell-duration="{ row }">
                <span class="text-sm">{{ fmtDuration(Number(row.duration)) }}</span>
              </template>
              <template #row-actions="{ row }">
                <MIconButton
                  icon="description"
                  label="View logs"
                  @click.stop="open(row)"
                />
              </template>
            </MTable>
            <MEmptyState
              v-else
              icon="build"
              title="No builds yet"
              description="Create a recipe and pipeline, then trigger your first build."
            >
              <template #actions>
                <MButton variant="tonal" icon="add" to="/recipes/new">Create a recipe</MButton>
              </template>
            </MEmptyState>
          </template>
        </MCard>

        <MCard variant="outlined" title="Fleet">
          <template #default>
            <div class="stack">
              <div class="flex items-center justify-between">
                <span class="text-sm text-on-surface-variant">Online</span>
                <span class="font-medium">{{ data?.runners.online ?? 0 }}</span>
              </div>
              <MProgressBar
                v-if="data && data.runners.total > 0"
                :value="(data.runners.online / data.runners.total) * 100"
                label="Runners online"
              />
              <div
                v-for="r in data?.runners.items ?? []"
                :key="r.id"
                class="flex items-center justify-between rounded-lg bg-surface-container px-3 py-2"
              >
                <div class="min-w-0">
                  <div class="truncate text-sm font-medium">{{ r.name }}</div>
                  <div class="truncate text-xs text-on-surface-variant">
                    {{ r.arch }} · {{ (r.labels ?? []).join(', ') || 'no labels' }}
                  </div>
                </div>
                <StatusChip :status="r.status" dot />
              </div>
              <MButton variant="text" icon="dns" to="/runners">Manage runners</MButton>
            </div>
          </template>
        </MCard>
      </div>

      <MCard variant="outlined" title="Job states">
        <template #default>
          <div class="flex flex-wrap gap-2">
            <span
              v-for="(n, status) in counts"
              :key="status"
              class="flex items-center gap-2 rounded-full bg-surface-container px-3 py-1 text-sm"
            >
              <StatusChip :status="String(status)" />
              <strong>{{ n }}</strong>
            </span>
          </div>
        </template>
      </MCard>
    </div>
  </div>
</template>
