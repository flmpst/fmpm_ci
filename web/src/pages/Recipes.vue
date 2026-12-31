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
  MSwitch,
  MTable,
  MTextField,
  useToast,
} from '@m3ui-vue/m3ui-vue'
import { api, ApiError } from '../api'
import type { Recipe } from '../types'
import { fmtRelative } from '../format'
import { canWrite, state } from '../store'

interface RecipeSyncFailure {
  name: string
  path: string
  error: string
}

interface RecipeSyncResponse {
  repo_url: string
  ref: string
  subdir: string
  dry_run: boolean
  total: number
  created: number
  updated: number
  unchanged: number
  failed?: RecipeSyncFailure[]
}

const router = useRouter()
const toast = useToast()
const recipes = ref<Recipe[]>([])
const loading = ref(true)
const error = ref('')
const toDelete = ref<Recipe | null>(null)
const deleting = ref(false)

const showSync = ref(false)
const syncing = ref(false)
const syncError = ref('')
const syncRepoUrl = ref('https://github.com/flmpst/recipes.git')
const syncRef = ref('main')
const syncSubdir = ref('packages')
const syncDryRun = ref(true)
const syncResult = ref<RecipeSyncResponse | null>(null)

const rows = computed<Record<string, unknown>[]>(() =>
  recipes.value.map((r) => ({
    id: r.id,
    name: r.name,
    version: r.version,
    arch: r.arch,
    description: r.description || '—',
    created_at: r.created_at,
    raw: r,
  })),
)
const columns = [
  { key: 'name', label: 'Name', sortable: true, priority: 1 },
  { key: 'version', label: 'Version', width: '120px', priority: 2 },
  { key: 'arch', label: 'Arch', width: '110px' },
  { key: 'description', label: 'Description' },
  { key: 'created_at', label: 'Created', width: '140px' },
]

async function load() {
  loading.value = true
  try {
    const resp = await api.get<{ recipes: Recipe[] }>('/api/v1/recipes')
    recipes.value = resp.recipes ?? []
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    loading.value = false
  }
}
onMounted(load)

function openSync() {
  syncError.value = ''
  syncResult.value = null
  showSync.value = true
}

async function runSync() {
  syncing.value = true
  syncError.value = ''
  syncResult.value = null
  try {
    const resp = await api.post<RecipeSyncResponse>('/api/v1/recipes/sync', {
      repo_url: syncRepoUrl.value.trim(),
      ref: syncRef.value.trim() || 'main',
      subdir: syncSubdir.value.trim() || 'packages',
      dry_run: syncDryRun.value,
    })
    syncResult.value = resp
    if (!resp.dry_run) {
      toast.success(`Synced ${resp.created} created, ${resp.updated} updated`)
      await load()
    }
  } catch (err) {
    syncError.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    syncing.value = false
  }
}

async function remove() {
  if (!toDelete.value) return
  deleting.value = true
  try {
    await api.del('/api/v1/recipes/' + toDelete.value.id)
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
        <h1 class="page-title">Recipes</h1>
        <p class="muted mt-1 text-sm">
          pkgbuilder-compatible recipe.toml documents. Name and version identify an immutable version.
        </p>
      </div>
      <div v-if="canWrite(state.user?.role)" class="row">
        <MButton variant="outlined" icon="sync" @click="openSync">Sync from Git</MButton>
        <MButton variant="filled" icon="add" to="/recipes/new">New recipe</MButton>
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
        @row-click="(row) => router.push('/recipes/' + String(row.id))"
      >
        <template #cell-name="{ row }">
          <span class="mono font-medium">{{ row.name }}</span>
        </template>
        <template #cell-version="{ row }">
          <span class="mono text-sm">{{ row.version }}</span>
        </template>
        <template #cell-description="{ row }">
          <span class="line-clamp-1 text-sm">{{ row.description }}</span>
        </template>
        <template #cell-created_at="{ row }">
          <span class="text-sm">{{ fmtRelative(String(row.created_at)) }}</span>
        </template>
        <template #row-actions="{ row }">
          <div class="flex items-center gap-1">
            <MIconButton icon="edit" label="Edit" @click.stop="router.push('/recipes/' + String(row.id))" />
            <MIconButton icon="delete" label="Delete" @click.stop="toDelete = row.raw as Recipe" />
          </div>
        </template>
      </MTable>
      <MEmptyState
        v-else-if="!loading"
        icon="description"
        title="No recipes"
        description="Upload a pkgbuilder recipe.toml, or sync an entire recipes repository from Git."
      >
        <template #actions>
          <div class="row">
            <MButton v-if="canWrite(state.user?.role)" variant="outlined" icon="sync" @click="openSync">Sync from Git</MButton>
            <MButton variant="tonal" icon="add" to="/recipes/new">Create a recipe</MButton>
          </div>
        </template>
      </MEmptyState>
    </MCard>

    <MDialog :model-value="showSync" title="Sync recipes from Git" @update:model-value="showSync = false">
      <div class="stack">
        <MAlert v-if="syncError" type="error" :title="syncError" closeable @close="syncError = ''" />
        <MTextField
          v-model="syncRepoUrl"
          label="Repository URL"
          hint="HTTP or HTTPS Git URL containing <subdir>/<pkg>/recipe.toml"
          required
        />
        <div class="grid gap-3 sm:grid-cols-2">
          <MTextField v-model="syncRef" label="Branch / tag" />
          <MTextField v-model="syncSubdir" label="Subdirectory" />
        </div>
        <MSwitch
          v-model="syncDryRun"
          label="Dry run (preview only)"
          description="Validate recipes and count changes without writing to the catalog."
        />

        <div v-if="syncResult" class="stack text-sm">
          <MAlert
            :type="syncResult.failed?.length ? 'warning' : 'success'"
            :title="syncResult.dry_run ? 'Dry run complete' : 'Sync complete'"
          >
            Total {{ syncResult.total }} · created {{ syncResult.created }} · updated {{ syncResult.updated }} ·
            unchanged {{ syncResult.unchanged }} · failed {{ syncResult.failed?.length ?? 0 }}
          </MAlert>
          <ul v-if="syncResult.failed?.length" class="max-h-40 overflow-y-auto rounded border border-outline-variant p-2 text-xs">
            <li v-for="f in syncResult.failed" :key="f.path" class="py-0.5">
              <strong class="mono">{{ f.name }}</strong> ({{ f.path }}): {{ f.error }}
            </li>
          </ul>
        </div>
      </div>
      <template #actions>
        <MButton variant="text" @click="showSync = false">Close</MButton>
        <MButton variant="filled" icon="sync" :loading="syncing" :disabled="!syncRepoUrl.trim()" @click="runSync">
          {{ syncDryRun ? 'Preview' : 'Sync now' }}
        </MButton>
      </template>
    </MDialog>

    <MDialog :model-value="Boolean(toDelete)" title="Delete recipe?" @update:model-value="toDelete = null">
      <p class="text-sm">
        Delete <strong>{{ toDelete?.name }} {{ toDelete?.version }}</strong>? Pipelines that reference it will stop
        building until you point them at another version.
      </p>
      <template #actions>
        <MButton variant="text" @click="toDelete = null">Cancel</MButton>
        <MButton variant="filled" color="error" :loading="deleting" @click="remove">Delete</MButton>
      </template>
    </MDialog>
  </div>
</template>
