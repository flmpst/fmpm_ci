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
  MSwitch,
  MTable,
  MTextField,
  useToast,
} from '@m3ui-vue/m3ui-vue'
import { api, ApiError } from '../api'
import type { Pipeline, Recipe } from '../types'
import { fmtRelative } from '../format'
import { canWrite, state } from '../store'

interface BatchPipelineFailure {
  recipe_id: string
  name: string
  error: string
}

interface BatchPipelineResponse {
  dry_run: boolean
  total: number
  created: number
  skipped: number
  failed?: BatchPipelineFailure[]
  names?: string[]
}

interface DepChainPlan {
  target: string
  total: number
  waves: string[][]
  skipped_published?: string[]
  missing_pipelines?: string[]
  broken_cycles?: string[]
}

interface DepChainStatus {
  id: string
  target: string
  status: string
  current_wave: number
  total_waves: number
  completed: number
  total: number
  active_pkg?: string
  failed_pkg?: string
  error?: string
  started_at: string
  finished_at?: string
}

const router = useRouter()
const toast = useToast()
const pipelines = ref<Pipeline[]>([])
const recipes = ref<Recipe[]>([])
const loading = ref(true)
const error = ref('')
const running = ref<string | null>(null)
const toDelete = ref<Pipeline | null>(null)
const deleting = ref(false)

const showBatch = ref(false)
const batching = ref(false)
const batchError = ref('')
const batchResult = ref<BatchPipelineResponse | null>(null)
const batchNameTemplate = ref('{{name}}')
const batchImage = ref('localhost/flmplinux-base:0.1-20261231')
const batchLabels = ref('linux, x86_64, flmplinux')
const batchArtifacts = ref('out/*.flp')
const batchDepsInstall = ref<'none' | 'auto' | 'command'>('none')
const batchDepsCommand = ref('')
const batchNetwork = ref(false)
const batchAllUnlinked = ref(true)
const batchDryRun = ref(true)
const batchFilter = ref('')
const selectedRecipeIds = ref<string[]>([])

const depChains = ref<DepChainStatus[]>([])
const depTarget = ref<Pipeline | null>(null)
const depSkipPublished = ref(true)
const depIncludeRunDeps = ref(false)
const depPlan = ref<DepChainPlan | null>(null)
const depLoading = ref(false)
const depStarting = ref(false)
const depError = ref('')
let depTimer: number | undefined

const depsOptions = [
  { label: 'None — image already has tools', value: 'none' },
  { label: 'Auto — install [depends].build', value: 'auto' },
  { label: 'Command — custom install script', value: 'command' },
]

const recipeName = computed(() => {
  const map: Record<string, string> = {}
  for (const r of recipes.value) map[r.id] = `${r.name} ${r.version}`
  return map
})

const linkedRecipeIds = computed(() => new Set(pipelines.value.map((p) => p.recipe_id)))

const unlinkedCount = computed(() =>
  recipes.value.filter((r) => !linkedRecipeIds.value.has(r.id)).length,
)

const filteredRecipes = computed(() => {
  const q = batchFilter.value.trim().toLowerCase()
  if (!q) return recipes.value
  return recipes.value.filter(
    (r) => r.name.toLowerCase().includes(q) || r.version.toLowerCase().includes(q) || r.arch.toLowerCase().includes(q),
  )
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
    const [p, r, c] = await Promise.all([
      api.get<{ pipelines: Pipeline[] }>('/api/v1/pipelines'),
      api.get<{ recipes: Recipe[] }>('/api/v1/recipes'),
      api.get<{ chains: DepChainStatus[] }>('/api/v1/dep-chains').catch(() => ({ chains: [] })),
    ])
    pipelines.value = p.pipelines ?? []
    recipes.value = r.recipes ?? []
    depChains.value = c.chains ?? []
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    loading.value = false
  }
}
async function refreshChains() {
  try {
    const resp = await api.get<{ chains: DepChainStatus[] }>('/api/v1/dep-chains')
    depChains.value = resp.chains ?? []
  } catch {
    /* ignore transient poll failures */
  }
}

onMounted(() => {
  load()
  depTimer = window.setInterval(() => {
    if (depChains.value.some((c) => c.status === 'running')) {
      refreshChains()
    }
  }, 4000)
})
onUnmounted(() => window.clearInterval(depTimer))

async function openRunDeps(p: Pipeline) {
  depTarget.value = p
  depPlan.value = null
  depError.value = ''
  await previewRunDeps()
}

async function previewRunDeps() {
  if (!depTarget.value) return
  depLoading.value = true
  depError.value = ''
  try {
    const resp = await api.post<{ dry_run: boolean; plan: DepChainPlan }>(
      `/api/v1/pipelines/${depTarget.value.id}/run-deps`,
      { skip_published: depSkipPublished.value, include_run_deps: depIncludeRunDeps.value, dry_run: true },
    )
    depPlan.value = resp.plan
  } catch (err) {
    depError.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    depLoading.value = false
  }
}

async function startRunDeps() {
  if (!depTarget.value) return
  depStarting.value = true
  depError.value = ''
  try {
    const resp = await api.post<{ chain: DepChainStatus; plan: DepChainPlan }>(
      `/api/v1/pipelines/${depTarget.value.id}/run-deps`,
      { skip_published: depSkipPublished.value, include_run_deps: depIncludeRunDeps.value, dry_run: false },
    )
    toast.success(`Started dependency chain for ${resp.plan.target} (${resp.plan.total} package(s), ${resp.plan.waves.length} wave(s))`)
    depTarget.value = null
    await refreshChains()
  } catch (err) {
    depError.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    depStarting.value = false
  }
}

function openBatch() {
  batchError.value = ''
  batchResult.value = null
  batchFilter.value = ''
  showBatch.value = true
}

function toggleRecipeSelection(rid: string) {
  const idx = selectedRecipeIds.value.indexOf(rid)
  if (idx >= 0) selectedRecipeIds.value.splice(idx, 1)
  else selectedRecipeIds.value.push(rid)
}

function selectUnlinked() {
  selectedRecipeIds.value = recipes.value.filter((r) => !linkedRecipeIds.value.has(r.id)).map((r) => r.id)
}

function selectFiltered() {
  const set = new Set(selectedRecipeIds.value)
  for (const r of filteredRecipes.value) set.add(r.id)
  selectedRecipeIds.value = [...set]
}

function clearSelection() {
  selectedRecipeIds.value = []
}

async function runBatch() {
  batching.value = true
  batchError.value = ''
  batchResult.value = null
  try {
    const resp = await api.post<BatchPipelineResponse>('/api/v1/pipelines/batch', {
      recipe_ids: batchAllUnlinked.value ? [] : selectedRecipeIds.value,
      all_unlinked: batchAllUnlinked.value,
      name_template: batchNameTemplate.value.trim() || '{{name}}',
      oci_image: batchImage.value.trim(),
      runner_labels: batchLabels.value
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean),
      artifacts: batchArtifacts.value
        .split('\n')
        .map((s) => s.trim())
        .filter(Boolean),
      deps_install: batchDepsInstall.value,
      deps_command: batchDepsInstall.value === 'command' ? batchDepsCommand.value : '',
      network: batchNetwork.value,
      on_conflict: 'skip',
      dry_run: batchDryRun.value,
    })
    batchResult.value = resp
    if (!resp.dry_run) {
      toast.success(`Created ${resp.created} pipeline(s), skipped ${resp.skipped}`)
      await load()
    }
  } catch (err) {
    batchError.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    batching.value = false
  }
}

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
      <div v-if="canWrite(state.user?.role)" class="row">
        <MButton variant="outlined" icon="library_add" @click="openBatch">Batch create</MButton>
        <MButton variant="filled" icon="add" to="/pipelines/new">New pipeline</MButton>
      </div>
    </div>

    <MAlert v-if="error" type="error" :title="error" closeable class="mb-4" @close="error = ''" />

    <div v-if="depChains.length" class="stack mb-4">
      <MAlert
        v-for="c in depChains.slice(0, 3)"
        :key="c.id"
        :type="c.status === 'failed' ? 'error' : c.status === 'success' ? 'success' : 'info'"
        :title="`Dependency chain: ${c.target} (${c.status})`"
      >
        Wave {{ c.current_wave }}/{{ c.total_waves }} · {{ c.completed }}/{{ c.total }} completed
        <span v-if="c.active_pkg"> · active: <span class="mono">{{ c.active_pkg }}</span></span>
        <span v-if="c.error"> · {{ c.error }}</span>
      </MAlert>
    </div>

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
              v-if="canWrite(state.user?.role)"
              icon="account_tree"
              label="Run with deps"
              @click.stop="openRunDeps(row.raw as Pipeline)"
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
        description="Create a recipe, then create pipelines individually or from a batch template."
      >
        <template #actions>
          <div class="row">
            <MButton v-if="canWrite(state.user?.role)" variant="outlined" icon="library_add" @click="openBatch">
              Batch create
            </MButton>
            <MButton variant="tonal" icon="add" to="/pipelines/new">Create a pipeline</MButton>
          </div>
        </template>
      </MEmptyState>
    </MCard>

    <MDialog :model-value="showBatch" title="Batch create pipelines" @update:model-value="showBatch = false">
      <div class="stack">
        <MAlert v-if="batchError" type="error" :title="batchError" closeable @close="batchError = ''" />
        <div class="grid gap-3 sm:grid-cols-2">
          <MTextField
            v-model="batchNameTemplate"
            label="Name template"
            hint="Supports {{name}}, {{version}}, {{arch}}"
          />
          <MTextField v-model="batchImage" label="OCI image" required />
        </div>
        <div class="grid gap-3 sm:grid-cols-2">
          <MTextField v-model="batchLabels" label="Runner labels" hint="Comma separated" />
          <MTextField v-model="batchArtifacts" label="Artifacts" hint="One glob per line" multiline :rows="2" />
        </div>
        <div class="grid gap-3 sm:grid-cols-2">
          <MSelect v-model="batchDepsInstall" label="Build dependencies" :options="depsOptions" />
          <MSwitch
            v-model="batchNetwork"
            label="Allow network access"
            description="Required when deps_install is auto."
          />
        </div>
        <MTextField
          v-if="batchDepsInstall === 'command'"
          v-model="batchDepsCommand"
          label="Dependency install command"
          multiline
          :rows="2"
        />

        <MSwitch
          v-model="batchAllUnlinked"
          :label="`All unlinked recipes (${unlinkedCount})`"
          description="Create a pipeline for every recipe that does not yet have one. Existing pipeline names are skipped."
        />

        <div v-if="!batchAllUnlinked" class="stack">
          <div class="flex flex-wrap items-center gap-2">
            <MTextField v-model="batchFilter" label="Filter recipes" class="min-w-44 flex-1" />
            <MButton variant="text" @click="selectUnlinked">Select unlinked</MButton>
            <MButton variant="text" @click="selectFiltered">Select filtered</MButton>
            <MButton variant="text" @click="clearSelection">Clear</MButton>
          </div>
          <div class="max-h-48 overflow-y-auto rounded border border-outline-variant p-2">
            <label
              v-for="r in filteredRecipes"
              :key="r.id"
              class="flex cursor-pointer items-center justify-between gap-2 rounded px-2 py-1 text-sm hover:bg-surface-container"
            >
              <span class="flex items-center gap-2">
                <input
                  type="checkbox"
                  :checked="selectedRecipeIds.includes(r.id)"
                  @change="toggleRecipeSelection(r.id)"
                />
                <span class="mono">{{ r.name }}</span>
                <span class="muted text-xs">{{ r.version }} ({{ r.arch }})</span>
              </span>
              <span v-if="linkedRecipeIds.has(r.id)" class="muted text-xs">linked</span>
            </label>
          </div>
          <div class="muted text-xs">Selected: {{ selectedRecipeIds.length }} recipe(s)</div>
        </div>

        <MSwitch
          v-model="batchDryRun"
          label="Dry run (preview only)"
          description="Validate template and show counts without creating pipelines."
        />

        <div v-if="batchResult" class="stack text-sm">
          <MAlert
            :type="batchResult.failed?.length ? 'warning' : 'success'"
            :title="batchResult.dry_run ? 'Dry run complete' : 'Batch create complete'"
          >
            Total {{ batchResult.total }} · created {{ batchResult.created }} · skipped {{ batchResult.skipped }} ·
            failed {{ batchResult.failed?.length ?? 0 }}
          </MAlert>
          <div v-if="batchResult.names?.length" class="muted text-xs">
            Preview: <span class="mono">{{ batchResult.names.slice(0, 12).join(', ') }}</span>
            <span v-if="batchResult.created > 12"> … (+{{ batchResult.created - 12 }} more)</span>
          </div>
          <ul v-if="batchResult.failed?.length" class="max-h-36 overflow-y-auto rounded border border-outline-variant p-2 text-xs">
            <li v-for="f in batchResult.failed" :key="f.recipe_id" class="py-0.5">
              <strong class="mono">{{ f.name || f.recipe_id }}</strong>: {{ f.error }}
            </li>
          </ul>
        </div>
      </div>
      <template #actions>
        <MButton variant="text" @click="showBatch = false">Close</MButton>
        <MButton
          variant="filled"
          icon="library_add"
          :loading="batching"
          :disabled="!batchAllUnlinked && !selectedRecipeIds.length"
          @click="runBatch"
        >
          {{ batchDryRun ? 'Preview' : 'Create pipelines' }}
        </MButton>
      </template>
    </MDialog>

    <MDialog :model-value="Boolean(depTarget)" title="Run with dependencies (DAG)" @update:model-value="depTarget = null">
      <div class="stack">
        <MAlert v-if="depError" type="error" :title="depError" closeable @close="depError = ''" />
        <p class="text-sm">
          Target: <strong class="mono">{{ depTarget?.name }}</strong>. ForgeCI resolves <code>[depends].build</code>
          (plus <code>[depends].run</code> for <code>meta</code>-tagged recipes or when toggled below)
          recursively, builds wave by wave, waits for each wave to publish to <code>/repo/</code>, and stops on failure.
        </p>
        <MSwitch
          v-model="depSkipPublished"
          label="Skip already published (.flp)"
          description="Packages already present in the configured repository publish directory are skipped."
          @update:model-value="previewRunDeps"
        />
        <MSwitch
          v-model="depIncludeRunDeps"
          label="Include runtime dependencies"
          description="Also walk [depends].run (recipes tagged 'meta' are always expanded)."
          @update:model-value="previewRunDeps"
        />
        <div v-if="depLoading" class="muted text-sm">Calculating dependency waves…</div>
        <div v-else-if="depPlan" class="stack text-sm">
          <MAlert
            :type="depPlan.missing_pipelines?.length ? 'warning' : 'success'"
            :title="`${depPlan.total} package(s) across ${depPlan.waves.length} wave(s)`"
          >
            Skipped published: {{ depPlan.skipped_published?.length ?? 0 }} · Missing pipelines:
            {{ depPlan.missing_pipelines?.length ?? 0 }} · Cycles broken: {{ depPlan.broken_cycles?.length ?? 0 }}
          </MAlert>
          <div class="max-h-56 overflow-y-auto rounded border border-outline-variant p-2 text-xs">
            <div v-for="(wave, idx) in depPlan.waves" :key="idx" class="py-1">
              <strong>Wave {{ idx + 1 }}</strong> ({{ wave.length }}):
              <span class="mono">{{ wave.join(', ') }}</span>
            </div>
          </div>
          <div v-if="depPlan.missing_pipelines?.length" class="text-xs text-warning">
            Missing pipelines (will be assumed preinstalled in image):
            <span class="mono">{{ depPlan.missing_pipelines.join(', ') }}</span>
          </div>
        </div>
      </div>
      <template #actions>
        <MButton variant="text" @click="depTarget = null">Cancel</MButton>
        <MButton
          variant="filled"
          icon="account_tree"
          :loading="depStarting"
          :disabled="depLoading || !depPlan || depPlan.total === 0"
          @click="startRunDeps"
        >
          Start chain
        </MButton>
      </template>
    </MDialog>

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
