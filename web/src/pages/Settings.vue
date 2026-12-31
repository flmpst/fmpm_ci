<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import {
  MAlert,
  MButton,
  MCard,
  MChip,
  MDivider,
  MProgressBar,
  MSwitch,
  MTextField,
  useToast,
} from '@m3ui-vue/m3ui-vue'
import { api, ApiError } from '../api'
import type { SettingsData, StorageData } from '../types'
import { state, isAdmin } from '../store'

const toast = useToast()
const settings = ref<SettingsData | null>(null)
const storage = ref<StorageData | null>(null)
const loading = ref(true)
const error = ref('')
const saving = ref(false)
const cleaning = ref(false)
const builtin = ref(true)
const repoPublishDir = ref('')
const repoIndexCommand = ref('')
const repoPublicUrl = ref('')
const savingRepo = ref(false)
const lastCleanup = ref<{ deleted: number } | null>(null)

const admin = computed(() => isAdmin(state.user?.role))

async function load() {
  loading.value = true
  try {
    const [s, st] = await Promise.all([
      api.get<SettingsData>('/api/v1/settings'),
      api.get<StorageData>('/api/v1/storage'),
    ])
    settings.value = s
    storage.value = st
    builtin.value = s.builtin_login_enabled
    repoPublishDir.value = s.repo_publish_dir ?? ''
    repoIndexCommand.value = s.repo_index_command ?? ''
    repoPublicUrl.value = s.repo_public_url ?? ''
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    loading.value = false
  }
}
onMounted(load)

async function toggleBuiltin(value: boolean) {
  saving.value = true
  try {
    const resp = await api.put<{ builtin_login_enabled: boolean }>('/api/v1/settings', {
      builtin_login_enabled: value,
    })
    builtin.value = resp.builtin_login_enabled
    toast.success(builtin.value ? 'Built-in login enabled' : 'Built-in login disabled')
    await load()
  } catch (err) {
    builtin.value = !value
    toast.error(err instanceof ApiError ? err.message : String(err))
  } finally {
    saving.value = false
  }
}

async function saveRepoSettings() {
  savingRepo.value = true
  try {
    const resp = await api.put<{ repo_publish_dir: string; repo_index_command: string }>('/api/v1/settings', {
      repo_publish_dir: repoPublishDir.value.trim(),
      repo_index_command: repoIndexCommand.value.trim(),
      repo_public_url: repoPublicUrl.value.trim(),
    })
    repoPublishDir.value = resp.repo_publish_dir ?? ''
    repoIndexCommand.value = resp.repo_index_command ?? ''
    repoPublicUrl.value = (resp as any).repo_public_url ?? ''
    toast.success('Repository auto-publish settings saved')
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : String(err))
  } finally {
    savingRepo.value = false
  }
}

async function cleanup() {
  cleaning.value = true
  try {
    const resp = await api.post<{ deleted: number; note?: string }>('/api/v1/storage/cleanup')
    lastCleanup.value = { deleted: resp.deleted ?? 0 }
    toast.success(resp.note ?? `${resp.deleted ?? 0} expired artifact(s) removed`)
    await load()
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : String(err))
  } finally {
    cleaning.value = false
  }
}
</script>

<template>
  <div class="page max-w-4xl">
    <div class="page-header">
      <div>
        <h1 class="page-title">Settings</h1>
        <p class="muted mt-1 text-sm">Runtime configuration read from the control server's config file.</p>
      </div>
      <MButton variant="outlined" icon="refresh" :loading="loading" @click="load">Refresh</MButton>
    </div>

    <MAlert v-if="error" type="error" :title="error" closeable class="mb-4" @close="error = ''" />

    <div class="stack">
      <MCard variant="outlined" title="Server">
        <template #default>
          <div class="grid gap-4 sm:grid-cols-2">
            <div>
              <div class="text-xs uppercase tracking-wide text-on-surface-variant">Version</div>
              <div class="mono mt-1">{{ settings?.version ?? '—' }}</div>
            </div>
            <div>
              <div class="text-xs uppercase tracking-wide text-on-surface-variant">Job lease</div>
              <div class="mt-1">{{ settings?.lease_seconds ?? 0 }} s</div>
            </div>
            <div>
              <div class="text-xs uppercase tracking-wide text-on-surface-variant">Heartbeat interval</div>
              <div class="mt-1">{{ settings?.heartbeat_seconds ?? 0 }} s</div>
            </div>
            <div>
              <div class="text-xs uppercase tracking-wide text-on-surface-variant">Artifact retention</div>
              <div class="mt-1">{{ settings?.retention_days ?? 0 }} days</div>
            </div>
          </div>
        </template>
      </MCard>

      <MCard v-if="admin" variant="outlined" title="Authentication">
        <template #default>
          <div class="flex flex-wrap items-start justify-between gap-4">
            <div class="max-w-xl">
              <div class="font-medium">Built-in password login</div>
              <p class="muted mt-1 text-sm">
                The first-boot administrator can sign in with a password. Disable this after connecting OIDC to force
                single sign-on.
              </p>
              <div class="mt-2 flex flex-wrap gap-2">
                <MChip :icon="settings?.oidc_enabled ? 'check_circle' : 'cancel'" :tone="settings?.oidc_enabled ? 'success' : 'neutral'">
                  OIDC {{ settings?.oidc_enabled ? 'configured' : 'not configured' }}
                </MChip>
                <MChip icon="shield" tone="neutral">Argon2id password hashing</MChip>
              </div>
            </div>
            <div class="flex flex-col items-end gap-1">
              <MSwitch
                :model-value="builtin"
                :disabled="saving || !settings?.oidc_enabled"
                aria-label="Allow password login"
                @update:model-value="toggleBuiltin"
              />
              <span class="text-xs text-on-surface-variant">{{ builtin ? 'Allowed' : 'Disabled' }}</span>
            </div>
          </div>
          <MAlert v-if="!settings?.oidc_enabled" type="info" class="mt-3" title="Lockout protection">
            Built-in login cannot be disabled until an OIDC provider is configured, so you cannot lock yourself out.
          </MAlert>
        </template>
      </MCard>

      <MCard variant="outlined" title="Artifact storage">
        <template #default>
          <div class="grid gap-4 sm:grid-cols-2">
            <div>
              <div class="text-xs uppercase tracking-wide text-on-surface-variant">Provider</div>
              <div class="mono mt-1">{{ storage?.provider ?? '—' }}</div>
            </div>
            <div>
              <div class="text-xs uppercase tracking-wide text-on-surface-variant">Retention</div>
              <div class="mt-1">{{ storage?.retention_days ?? 0 }} days</div>
            </div>
            <div class="sm:col-span-2">
              <div class="text-xs uppercase tracking-wide text-on-surface-variant">Attachment directory</div>
              <div class="mono mt-1 break-all text-sm">{{ storage?.attachment_dir ?? '—' }}</div>
            </div>
          </div>
          <div class="mt-3 flex flex-wrap gap-2">
            <MChip icon="visibility" :tone="storage?.read ? 'success' : 'neutral'">read</MChip>
            <MChip icon="edit" :tone="storage?.write ? 'success' : 'neutral'">write</MChip>
            <MChip icon="cloud" tone="neutral">local primary + optional remote mirror</MChip>
          </div>
          <MDivider class="my-4" />
          <div class="flex flex-wrap items-center justify-between gap-3">
            <p class="muted max-w-xl text-sm">
              Remove artifact rows and blobs older than the retention window. Local files are deleted first; mirror
              failures never remove the local copy.
            </p>
            <MButton
              v-if="admin"
              variant="tonal"
              icon="cleaning_services"
              :loading="cleaning"
              :disabled="!storage?.retention_days"
              @click="cleanup"
            >
              Run cleanup
            </MButton>
          </div>
          <MProgressBar v-if="cleaning" indeterminate class="mt-3" label="Cleaning up" />
          <MAlert v-if="lastCleanup" type="success" class="mt-3" title="Cleanup complete">
            {{ lastCleanup.deleted }} artifact(s) removed.
          </MAlert>
        </template>
      </MCard>

      <MCard v-if="admin" variant="outlined" title="Repository auto-publish">
        <template #default>
          <p class="muted mb-3 text-sm">
            When a build succeeds, copy produced <code>.flp</code> artifacts into a local repository directory and
            optionally run an index command (serialized by a server lock). Leave the directory empty to disable.
          </p>
          <div class="stack">
            <MTextField
              v-model="repoPublishDir"
              label="Publish directory (absolute path)"
              hint="Example: /mnt/lfs/home/alhsk/flmp-repo"
            />
            <MTextField
              v-model="repoPublicUrl"
              label="Container repository URL (optional)"
              hint="When set, ForgeCI auto-writes /etc/fmpm/repos.d/forgeci.toml inside build containers (e.g. http://host.containers.internal:8080/repo)."
            />
            <MTextField
              v-model="repoIndexCommand"
              label="Index command (optional)"
              hint="Executed via sh -c inside the publish directory after new .flp files are copied."
            />
            <MAlert v-if="repoPublishDir" type="info" title="Built-in HTTP repository">
              Served read-only at <code>/repo/</code> on this ForgeCI server (for example
              <code>http://host.containers.internal:8080/repo/</code> from Podman containers).
            </MAlert>
            <div class="flex justify-end">
              <MButton variant="filled" icon="save" :loading="savingRepo" @click="saveRepoSettings">
                Save repository settings
              </MButton>
            </div>
          </div>
        </template>
      </MCard>

      <MCard variant="outlined" title="Security model">
        <template #default>
          <ul class="list-disc space-y-1 pl-5 text-sm">
            <li>Runners only connect outbound; the control server never dials a runner.</li>
            <li>Every job runs in its own unprivileged OCI container with a per-job workspace.</li>
            <li>Build containers get no runner credentials, no host directories other than the workspace, and no network by default.</li>
            <li>Artifact paths are workspace-relative; traversal and symlinks outside the workspace are rejected.</li>
          </ul>
        </template>
      </MCard>
    </div>
  </div>
</template>
