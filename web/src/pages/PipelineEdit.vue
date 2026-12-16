<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  MAlert,
  MButton,
  MCard,
  MChip,
  MDivider,
  MMultiSelect,
  MSelect,
  MSwitch,
  MTextField,
} from '@m3ui-vue/m3ui-vue'
import { api, ApiError } from '../api'
import type { Attachment, Pipeline, Recipe } from '../types'

const route = useRoute()
const router = useRouter()
const id = computed(() => route.params.id as string | undefined)
const isEdit = computed(() => Boolean(id.value))

const recipes = ref<Recipe[]>([])
const attachments = ref<Attachment[]>([])

const name = ref('')
const recipeId = ref('')
const image = ref('alpine:3.20')
const labels = ref('')
const envText = ref('')
const cron = ref('')
const provider = ref('')
const secret = ref('')
const branches = ref('')
const artifacts = ref('')
const timeout = ref('21600')
const selectedAttachments = ref<string[]>([])
const network = ref(false)
const depsInstall = ref<'none' | 'auto' | 'command'>('none')
const depsCommand = ref('')

const busy = ref(false)
const loading = ref(true)
const error = ref('')
const saved = ref<Pipeline | null>(null)

const recipeOptions = computed(() =>
  recipes.value.map((r) => ({ label: `${r.name} ${r.version} (${r.arch})`, value: r.id })),
)
const attachmentOptions = computed(() =>
  attachments.value.map((a) => ({ label: `${a.filename} · ${a.sha256.slice(0, 10)}`, value: a.id })),
)
const providerOptions = [
  { label: 'None (manual / cron)', value: '' },
  { label: 'GitHub', value: 'github' },
  { label: 'GitLab', value: 'gitlab' },
  { label: 'Gitea', value: 'gitea' },
]
const depsOptions = [
  { label: 'None — image must already contain the tools', value: 'none' },
  { label: 'Auto — install [depends].build with the image package manager', value: 'auto' },
  { label: 'Command — run a custom install command', value: 'command' },
]

function parseEnv(text: string): Record<string, string> {
  const out: Record<string, string> = {}
  for (const raw of text.split('\n')) {
    const line = raw.trim()
    if (!line || line.startsWith('#')) continue
    const eq = line.indexOf('=')
    if (eq <= 0) continue
    out[line.slice(0, eq).trim()] = line.slice(eq + 1)
  }
  return out
}

function envToText(env: Record<string, string> | null | undefined): string {
  return Object.entries(env ?? {})
    .map(([k, v]) => `${k}=${v}`)
    .join('\n')
}

onMounted(async () => {
  try {
    const [rec, att] = await Promise.all([
      api.get<{ recipes: Recipe[] }>('/api/v1/recipes'),
      api.get<{ attachments: Attachment[] }>('/api/v1/attachments'),
    ])
    recipes.value = rec.recipes ?? []
    attachments.value = att.attachments ?? []
    if (!isEdit.value && recipes.value.length) recipeId.value = recipes.value[0].id

    if (isEdit.value) {
      const resp = await api.get<{ pipeline: Pipeline }>('/api/v1/pipelines/' + id.value)
      const p = resp.pipeline
      saved.value = p
      name.value = p.name
      recipeId.value = p.recipe_id
      image.value = p.oci_image
      labels.value = (p.runner_labels ?? []).join(', ')
      envText.value = envToText(p.env)
      cron.value = p.cron ?? ''
      provider.value = p.git_provider ?? ''
      branches.value = p.branch_filter ?? ''
      artifacts.value = (p.artifacts ?? []).join('\n')
      timeout.value = String(p.timeout_seconds || 21600)
      selectedAttachments.value = [...(p.attachments ?? [])]
      network.value = Boolean(p.network)
      depsInstall.value = p.deps_install || 'none'
      depsCommand.value = p.deps_command ?? ''
    }
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    loading.value = false
  }
})

const webhookUrl = computed(() => {
  if (!saved.value || !saved.value.git_provider) return ''
  return `${location.origin}/api/v1/webhooks/${saved.value.git_provider}/${saved.value.id}`
})

async function save() {
  error.value = ''
  if (depsInstall.value === 'auto' && !network.value) {
    error.value = 'Auto dependency installation requires network access.'
    return
  }
  if (depsInstall.value === 'command' && !depsCommand.value.trim()) {
    error.value = 'Enter the dependency install command or switch to another mode.'
    return
  }
  busy.value = true
  const payload = {
    name: name.value.trim(),
    recipe_id: recipeId.value,
    oci_image: image.value.trim(),
    runner_labels: labels.value
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean),
    env: parseEnv(envText.value),
    cron: cron.value.trim(),
    git_provider: provider.value,
    webhook_secret: secret.value || undefined,
    branch_filter: branches.value.trim(),
    artifacts: artifacts.value
      .split('\n')
      .map((s) => s.trim())
      .filter(Boolean),
    timeout_seconds: Number(timeout.value) || 21600,
    attachments: selectedAttachments.value,
    network: network.value,
    deps_install: depsInstall.value,
    deps_command: depsInstall.value === 'command' ? depsCommand.value : '',
  }
  try {
    if (isEdit.value) {
      await api.put('/api/v1/pipelines/' + id.value, payload)
    } else {
      const resp = await api.post<{ pipeline: Pipeline }>('/api/v1/pipelines', payload)
      saved.value = resp.pipeline
    }
    router.push('/pipelines')
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="page max-w-4xl">
    <div class="page-header">
      <div>
        <h1 class="page-title">{{ isEdit ? 'Edit pipeline' : 'New pipeline' }}</h1>
        <p class="muted mt-1 text-sm">Bind a recipe version to an OCI image, runners, inputs and outputs.</p>
      </div>
      <MButton variant="text" icon="arrow_back" to="/pipelines">Back</MButton>
    </div>

    <form class="stack" @submit.prevent="save">
      <MAlert v-if="error" type="error" :title="error" closeable @close="error = ''" />

      <MCard variant="outlined" title="Basics">
        <div class="grid gap-4 md:grid-cols-2">
          <MTextField v-model="name" label="Pipeline name" required />
          <MSelect v-model="recipeId" label="Recipe" :options="recipeOptions" required />
          <MTextField v-model="image" label="OCI image" hint="Any image with a POSIX shell; the recipe commands run inside it." required />
          <MTextField v-model="labels" label="Runner labels" hint="Comma separated; a runner must provide every label." />
        </div>
        <div v-if="!recipes.length" class="mt-4">
          <MAlert type="warning" title="No recipes yet">Create a recipe first, then come back to build a pipeline.</MAlert>
        </div>
      </MCard>

      <MCard variant="outlined" title="Build environment">
        <div class="stack">
          <MSwitch
            v-model="network"
            label="Allow network access"
            description="Needed to install dependencies or download code. Off runs the container with --network none."
          />
          <MSelect v-model="depsInstall" label="Build dependencies" :options="depsOptions" />
          <MTextField
            v-if="depsInstall === 'command'"
            v-model="depsCommand"
            label="Dependency install command"
            multiline
            :rows="3"
            hint="Runs once before the first stage in the same container, e.g. apt-get update && apt-get install -y --no-install-recommends gcc make zlib1g-dev"
          />
          <p class="muted text-sm">
            Auto mode uses the image's package manager (apk, apt-get, dnf, microdnf, yum, pacman or
            zypper) with the recipe's <code>[depends].build</code> packages. Names must match the
            image's distribution, so use Command mode to remap them. Installing dependencies makes
            the container root filesystem writable for that job.
          </p>
        </div>
      </MCard>

      <MCard variant="outlined" title="Inputs & environment">
        <div class="stack">
          <MMultiSelect
            v-model="selectedAttachments"
            label="Attachments"
            hint="Files placed in the workspace before the build (kernel .config, patches, scripts)."
            :options="attachmentOptions"
            searchable
          />
          <MTextField
            v-model="envText"
            label="Environment"
            multiline
            :rows="4"
            hint="One KEY=value per line. Values are passed to every build stage."
          />
        </div>
      </MCard>

      <MCard variant="outlined" title="Outputs">
        <MTextField
          v-model="artifacts"
          label="Artifact globs"
          multiline
          :rows="4"
          hint="Workspace-relative globs collected after a successful build, e.g. out/*.tar.gz or pkg/**/*.pkg.tar.*"
        />
      </MCard>

      <MCard variant="outlined" title="Triggers">
        <div class="grid gap-4 md:grid-cols-2">
          <MTextField v-model="cron" label="Cron schedule" placeholder="0 3 * * *" hint="robfig/cron syntax: minute hour day month weekday." />
          <MTextField v-model="timeout" label="Timeout (seconds)" type="number" hint="Overall job budget; 21600 = six hours." />
          <MSelect v-model="provider" label="Git webhook provider" :options="providerOptions" />
          <MTextField v-model="branches" label="Branch filter" placeholder="main" hint="Only matching refs trigger a build." />
        </div>
        <MTextField
          v-if="provider"
          v-model="secret"
          label="Webhook secret"
          type="password"
          class="mt-4"
          :hint="isEdit ? 'Leave blank to keep the current secret.' : 'Required when a provider is selected.'"
        />
        <template v-if="webhookUrl">
          <MDivider class="my-4" />
          <div class="text-sm text-on-surface-variant">Webhook URL</div>
          <MChip class="mt-2" icon="link">{{ webhookUrl }}</MChip>
        </template>
      </MCard>

      <div class="row justify-end">
        <MButton variant="text" to="/pipelines">Cancel</MButton>
        <MButton type="submit" variant="filled" icon="save" :loading="busy" :disabled="busy || !recipeId">
          {{ isEdit ? 'Save changes' : 'Create pipeline' }}
        </MButton>
      </div>
    </form>
  </div>
</template>
