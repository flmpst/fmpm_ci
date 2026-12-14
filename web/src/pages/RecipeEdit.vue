<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  MAlert,
  MButton,
  MCard,
  MChip,
  MDivider,
  MTextField,
  useToast,
} from '@m3ui-vue/m3ui-vue'
import RecipeEditor from '../components/RecipeEditor.vue'
import { api, ApiError } from '../api'
import type { Recipe, ValidationResult } from '../types'
import { canWrite, state } from '../store'

const route = useRoute()
const router = useRouter()
const toast = useToast()
const id = computed(() => route.params.id as string | undefined)
const isEdit = computed(() => Boolean(id.value))

const template = `[package]
name = "example"
version = "1.0"
release = 1
description = "A ForgeCI example package"
arch = "x86_64"
licenses = ["MIT"]
tags = ["example"]

[depends]
build = []
run = []

[build]
system = "custom"
compile = """
set -eu
mkdir -p "$PKGDIR"
echo "hello from ForgeCI" > "$BUILDDIR/hello.txt"
install -Dm644 "$BUILDDIR/hello.txt" "$PKGDIR/hello.txt"
"""
`

const content = ref(template)
const loaded = ref<Recipe | null>(null)
const loading = ref(true)
const busy = ref(false)
const validating = ref(false)
const validation = ref<ValidationResult | null>(null)
const error = ref('')
const dirty = ref(false)
const fileInput = ref<HTMLInputElement | null>(null)

const lines = computed(() => content.value.split('\n').length)

onMounted(async () => {
  try {
    if (isEdit.value) {
      const rec = await api.get<Recipe>('/api/v1/recipes/' + id.value)
      loaded.value = rec
      content.value = rec.content ?? ''
    }
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    loading.value = false
  }
})

function update(value: string) {
  content.value = value
  dirty.value = true
  validation.value = null
}

async function validate(): Promise<boolean> {
  validating.value = true
  error.value = ''
  try {
    const resp = await api.post<Recipe & { validation: ValidationResult }>('/api/v1/recipes/validate', {
      content: content.value,
    })
    validation.value = resp.validation
    return resp.validation.valid
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
    return false
  } finally {
    validating.value = false
  }
}

async function save() {
  busy.value = true
  error.value = ''
  try {
    if (isEdit.value) {
      const updated = await api.put<Recipe>('/api/v1/recipes/' + id.value, { content: content.value })
      dirty.value = false
      toast.success('Recipe updated')
      router.replace('/recipes/' + updated.id)
      loaded.value = updated
    } else {
      const created = await api.post<Recipe>('/api/v1/recipes', { content: content.value })
      dirty.value = false
      toast.success('Recipe created')
      router.replace('/recipes/' + created.id)
      loaded.value = created
    }
  } catch (err) {
    if (err instanceof ApiError) {
      error.value = err.details.length ? `${err.message}: ${err.details.join('; ')}` : err.message
    } else {
      error.value = String(err)
    }
  } finally {
    busy.value = false
  }
}

function loadFile(ev: Event) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) return
  const reader = new FileReader()
  reader.onload = () => {
    update(String(reader.result ?? ''))
    toast.success(`Loaded ${file.name}`)
  }
  reader.readAsText(file)
  input.value = ''
}
</script>

<template>
  <div class="page max-w-6xl">
    <div class="page-header">
      <div>
        <h1 class="page-title">{{ isEdit ? 'Recipe' : 'New recipe' }}</h1>
        <p class="muted mt-1 text-sm">
          <span v-if="loaded" class="mono">{{ loaded.name }} {{ loaded.version }}</span>
          <span v-else>Write or upload a pkgbuilder recipe.toml.</span>
          · {{ lines }} lines
        </p>
      </div>
      <div class="row">
        <MButton variant="text" icon="arrow_back" to="/recipes">Back</MButton>
        <input ref="fileInput" type="file" accept=".toml,text/plain" class="hidden" @change="loadFile" />
        <MButton variant="outlined" icon="upload_file" @click="fileInput?.click()">
          Load file
        </MButton>
        <MButton variant="tonal" icon="fact_check" :loading="validating" @click="validate">Validate</MButton>
        <MButton
          v-if="canWrite(state.user?.role)"
          variant="filled"
          icon="save"
          :loading="busy"
          :disabled="busy || !dirty"
          @click="save"
        >
          {{ isEdit ? 'Save' : 'Create' }}
        </MButton>
      </div>
    </div>

    <MAlert v-if="error" type="error" title="Recipe error" closeable class="mb-4" @close="error = ''">
      {{ error }}
    </MAlert>

    <div class="grid gap-4 lg:grid-cols-[1fr_320px]">
      <MCard variant="outlined">
        <template #default>
          <RecipeEditor :model-value="content" :readonly="!canWrite(state.user?.role)" @update:model-value="update" />
        </template>
      </MCard>

      <div class="stack">
        <MCard variant="filled" title="Validation">
          <template #default>
            <MAlert
              v-if="validation?.valid"
              type="success"
              title="Recipe is valid"
            >
              {{ validation.name }} {{ validation.version }} · {{ validation.arch }}
            </MAlert>
            <MAlert v-else-if="validation && !validation.valid" type="error" title="Fix these problems">
              <ul class="list-disc pl-4">
                <li v-for="e in validation.errors" :key="e" class="text-xs">{{ e }}</li>
              </ul>
            </MAlert>
            <p v-else class="muted text-sm">
              Run validation to check the TOML against the pkgbuilder meta v2 schema before saving.
            </p>
            <MDivider class="my-3" />
            <div class="flex flex-wrap gap-2">
              <MChip icon="package_2">[package]</MChip>
              <MChip icon="download">[[sources]]</MChip>
              <MChip icon="handyman">[build]</MChip>
              <MChip icon="devices">[arch.*]</MChip>
              <MChip icon="call_split">[split.*]</MChip>
            </div>
          </template>
        </MCard>

        <MCard variant="outlined" title="Build contract">
          <template #default>
            <p class="muted text-sm">
              The runner executes each build stage in an isolated container. Available environment:
            </p>
            <div class="mt-3 flex flex-wrap gap-1.5">
              <MChip v-for="v in ['SRCDIR', 'BUILDDIR', 'PKGDIR', 'LIBDIR', 'PKGNAME', 'PKGVER', 'ARCH', 'JOBS']" :key="v" icon="terminal">
                {{ v }}
              </MChip>
            </div>
            <p class="muted mt-3 text-xs">
              Sources are downloaded to <code>$SRCDIR</code>; install outputs into <code>$PKGDIR</code>. Artifacts are
              collected by the pipeline globs after the build.
            </p>
          </template>
        </MCard>
      </div>
    </div>
  </div>
</template>
