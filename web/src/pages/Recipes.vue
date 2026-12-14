<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { MAlert, MButton, MCard, MDialog, MEmptyState, MIconButton, MTable } from '@m3ui-vue/m3ui-vue'
import { api, ApiError } from '../api'
import type { Recipe } from '../types'
import { fmtRelative } from '../format'
import { canWrite, state } from '../store'

const router = useRouter()
const recipes = ref<Recipe[]>([])
const loading = ref(true)
const error = ref('')
const toDelete = ref<Recipe | null>(null)
const deleting = ref(false)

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
      <MButton v-if="canWrite(state.user?.role)" variant="filled" icon="add" to="/recipes/new">New recipe</MButton>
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
        description="Upload a pkgbuilder recipe.toml, or start from the template."
      >
        <template #actions>
          <MButton variant="tonal" icon="add" to="/recipes/new">Create a recipe</MButton>
        </template>
      </MEmptyState>
    </MCard>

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
