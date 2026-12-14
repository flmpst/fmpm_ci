<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import {
  MAlert,
  MButton,
  MCard,
  MDialog,
  MEmptyState,
  MIconButton,
  MTable,
} from '@m3ui-vue/m3ui-vue'
import { api, ApiError } from '../api'
import type { Pipeline, Recipe } from '../types'
import { fmtRelative } from '../format'
import { canWrite, state } from '../store'

const router = useRouter()
const pipelines = ref<Pipeline[]>([])
const recipes = ref<Recipe[]>([])
const loading = ref(true)
const error = ref('')
const running = ref<string | null>(null)
const toDelete = ref<Pipeline | null>(null)
const deleting = ref(false)

const recipeName = computed(() => {
  const map: Record<string, string> = {}
  for (const r of recipes.value) map[r.id] = `${r.name} ${r.version}`
  return map
})

const rows = computed<Record<string, unknown>[]>(() =>
  pipelines.value.map((p) => ({
    id: p.id,
    name: p.name,
    recipe: recipeName.value[p.recipe_id] ?? '—',
    image: p.oci_image,
    labels: (p.runner_labels ?? []).join(', ') || 'any',
    cron: p.cron || '—',
    created_at: p.created_at,
    raw: p,
  })),
)

const columns = [
  { key: 'name', label: 'Pipeline', sortable: true, priority: 1 },
  { key: 'recipe', label: 'Recipe', priority: 2 },
  { key: 'image', label: 'Image' },
  { key: 'labels', label: 'Labels' },
  { key: 'cron', label: 'Cron', width: '130px' },
  { key: 'created_at', label: 'Created', width: '140px' },
]

async function load() {
  loading.value = true
  try {
    const [p, r] = await Promise.all([
      api.get<{ pipelines: Pipeline[] }>('/api/v1/pipelines'),
      api.get<{ recipes: Recipe[] }>('/api/v1/recipes'),
    ])
    pipelines.value = p.pipelines ?? []
    recipes.value = r.recipes ?? []
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    loading.value = false
  }
}
onMounted(load)

async function run(p: Pipeline) {
  running.value = p.id
  try {
    const resp = await api.post<{ job: { id: string } }>(`/api/v1/pipelines/${p.id}/run`)
    router.push('/jobs/' + resp.job.id)
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    running.value = null
  }
}

async function remove() {
  if (!toDelete.value) return
  deleting.value = true
  try {
    await api.del('/api/v1/pipelines/' + toDelete.value.id)
    toDelete.value = null
    await load()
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
        <h1 class="page-title">Pipelines</h1>
        <p class="muted mt-1 text-sm">A pipeline pins a recipe version and selects where and how it builds.</p>
      </div>
      <MButton v-if="canWrite(state.user?.role)" variant="filled" icon="add" to="/pipelines/new">New pipeline</MButton>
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
        @row-click="(row) => router.push('/pipelines/' + String(row.id))"
      >
        <template #cell-name="{ row }">
          <div class="font-medium">{{ row.name }}</div>
        </template>
        <template #cell-image="{ row }">
          <span class="mono text-xs">{{ row.image }}</span>
        </template>
        <template #cell-created_at="{ row }">
          <span class="text-sm">{{ fmtRelative(String(row.created_at)) }}</span>
        </template>
        <template #row-actions="{ row }">
          <div class="flex items-center gap-1">
            <MIconButton
              icon="play_arrow"
              label="Run build"
              variant="tonal"
              :disabled="running === row.id"
              @click.stop="run(row.raw as Pipeline)"
            />
            <MIconButton
              icon="edit"
              label="Edit pipeline"
              @click.stop="router.push('/pipelines/' + String(row.id))"
            />
            <MIconButton
              icon="delete"
              label="Delete pipeline"
              @click.stop="toDelete = row.raw as Pipeline"
            />
          </div>
        </template>
      </MTable>
      <MEmptyState
        v-else-if="!loading"
        icon="route"
        title="No pipelines"
        description="Create a recipe, then a pipeline to build it on your runners."
      >
        <template #actions>
          <MButton variant="tonal" icon="add" to="/pipelines/new">Create a pipeline</MButton>
        </template>
      </MEmptyState>
    </MCard>

    <MDialog :model-value="Boolean(toDelete)" title="Delete pipeline?" @update:model-value="toDelete = null">
      <p class="text-sm">
        Delete <strong>{{ toDelete?.name }}</strong>? Existing builds and artifacts are kept.
      </p>
      <template #actions>
        <MButton variant="text" @click="toDelete = null">Cancel</MButton>
        <MButton variant="filled" color="error" :loading="deleting" @click="remove">Delete</MButton>
      </template>
    </MDialog>
  </div>
</template>
