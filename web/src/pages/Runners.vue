<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import {
  MAlert,
  MButton,
  MCard,
  MChip,
  MDialog,
  MEmptyState,
  MIcon,
  MIconButton,
  MTable,
  MTextField,
  MTabs,
  useToast,
} from '@m3ui-vue/m3ui-vue'
import StatusChip from '../components/StatusChip.vue'
import { api, ApiError } from '../api'
import type { PairToken, Runner } from '../types'
import { fmtRelative } from '../format'
import { isMaintainer, state } from '../store'

const toast = useToast()
const runners = ref<Runner[]>([])
const tokens = ref<PairToken[]>([])
const loading = ref(true)
const error = ref('')
const tab = ref('runners')
const refreshTimer = ref<number>()

const pairOpen = ref(false)
const pairLabel = ref('')
const pairMinutes = ref('60')
const pairBusy = ref(false)
const newToken = ref<{ token: string; label: string; expires_at: string } | null>(null)

const rotateOpen = ref(false)
const rotateTarget = ref<Runner | null>(null)
const rotateBusy = ref(false)
const rotatedKey = ref('')

const confirmAction = ref<{ kind: 'delete' | 'revoke'; runner: Runner } | null>(null)
const actionBusy = ref(false)

const canManage = computed(() => isMaintainer(state.user?.role))

const runnerRows = computed<Record<string, unknown>[]>(() =>
  runners.value.map((r) => ({ ...r })),
)
const runnerColumns = [
  { key: 'name', label: 'Runner', sortable: true, priority: 1 },
  { key: 'status', label: 'Status', width: '110px', priority: 2 },
  { key: 'arch', label: 'Arch', width: '100px' },
  { key: 'labels', label: 'Labels' },
  { key: 'last_heartbeat_at', label: 'Last heartbeat', width: '150px' },
]

const tokenRows = computed<Record<string, unknown>[]>(() =>
  tokens.value.map((t) => ({ ...t })),
)
const tokenColumns = [
  { key: 'label', label: 'Label' },
  { key: 'created_at', label: 'Created', width: '150px' },
  { key: 'expires_at', label: 'Expires', width: '150px' },
  { key: 'state', label: 'State', width: '110px' },
]

async function load() {
  try {
    const [r, t] = await Promise.all([
      api.get<{ runners: Runner[] }>('/api/v1/runners'),
      api.get<{ tokens: PairToken[] }>('/api/v1/pair-tokens'),
    ])
    runners.value = r.runners ?? []
    tokens.value = t.tokens ?? []
    error.value = ''
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  load()
  refreshTimer.value = window.setInterval(load, 5000)
})
onUnmounted(() => window.clearInterval(refreshTimer.value))

async function createToken() {
  pairBusy.value = true
  try {
    const resp = await api.post<{ token: string; label: string; expires_at: string }>('/api/v1/pair-tokens', {
      label: pairLabel.value || 'runner',
      expires_minutes: Number(pairMinutes.value) || 60,
    })
    newToken.value = resp
    await load()
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : String(err))
  } finally {
    pairBusy.value = false
  }
}

async function rotate() {
  if (!rotateTarget.value) return
  rotateBusy.value = true
  try {
    const resp = await api.post<{ api_key: string }>(`/api/v1/runners/${rotateTarget.value.id}/rotate`)
    rotatedKey.value = resp.api_key
    toast.success('Runner key rotated')
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : String(err))
  } finally {
    rotateBusy.value = false
  }
}

async function runAction() {
  if (!confirmAction.value) return
  actionBusy.value = true
  try {
    const { kind, runner } = confirmAction.value
    if (kind === 'delete') {
      await api.del('/api/v1/runners/' + runner.id)
      toast.success('Runner deleted')
    } else {
      await api.post(`/api/v1/runners/${runner.id}/revoke`)
      toast.success('Runner revoked')
    }
    confirmAction.value = null
    await load()
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : String(err))
  } finally {
    actionBusy.value = false
  }
}

async function revokeToken(t: PairToken) {
  try {
    await api.del('/api/v1/pair-tokens/' + t.id)
    toast.success('Pairing token revoked')
    await load()
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : String(err))
  }
}

async function copy(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    toast.success('Copied')
  } catch {
    toast.error('Clipboard unavailable — select the text manually')
  }
}

function runnerState(t: PairToken): string {
  if (t.revoked_at) return 'revoked'
  if (t.used_at) return 'used'
  if (new Date(t.expires_at).getTime() < Date.now()) return 'expired'
  return 'active'
}
</script>

<template>
  <div class="page">
    <div class="page-header">
      <div>
        <h1 class="page-title">Runners</h1>
        <p class="muted mt-1 text-sm">
          Runners pull work from the control server; they are never contacted inbound.
        </p>
      </div>
      <MButton v-if="canManage" variant="filled" icon="add_link" @click="pairOpen = true">Pair a runner</MButton>
    </div>

    <MAlert v-if="error" type="error" :title="error" closeable class="mb-4" @close="error = ''" />

    <MCard variant="outlined">
      <template #default>
        <MTabs
          v-model="tab"
          :tabs="[
            { value: 'runners', label: `Runners (${runners.length})`, icon: 'dns' },
            { value: 'tokens', label: `Pairing tokens (${tokens.length})`, icon: 'key' },
          ]"
        />
        <div v-if="tab === 'runners'" class="mt-3">
          <MTable
        mobile-layout="priority"
            v-if="runnerRows.length"
            :columns="runnerColumns"
            :rows="runnerRows"
            row-key="id"
            :loading="loading"
          >
            <template #cell-name="{ row }">
              <div class="font-medium">{{ row.name }}</div>
              <div class="mono text-xs text-on-surface-variant">{{ String(row.id).slice(0, 12) }}…</div>
            </template>
            <template #cell-status="{ row }">
              <StatusChip :status="String(row.status)" dot />
            </template>
            <template #cell-labels="{ row }">
              <div class="flex flex-wrap gap-1">
                <MChip v-for="l in (row.labels as string[]) ?? []" :key="l" icon="label">{{ l }}</MChip>
                <span v-if="!((row.labels as string[]) ?? []).length" class="muted text-sm">any</span>
              </div>
            </template>
            <template #cell-last_heartbeat_at="{ row }">
              <span class="text-sm">{{ fmtRelative(String(row.last_heartbeat_at)) }}</span>
            </template>
            <template #row-actions="{ row }">
              <div v-if="canManage" class="flex items-center gap-1">
                <MIconButton
                  icon="key"
                  label="Rotate key"
                  @click.stop="rotateTarget = row as unknown as Runner; rotatedKey = ''; rotateOpen = true"
                />
                <MIconButton
                  icon="block"
                  label="Revoke"
                  @click.stop="confirmAction = { kind: 'revoke', runner: row as unknown as Runner }"
                />
                <MIconButton
                  icon="delete"
                  label="Delete"
                  @click.stop="confirmAction = { kind: 'delete', runner: row as unknown as Runner }"
                />
              </div>
            </template>
          </MTable>
          <MEmptyState
            v-else-if="!loading"
            icon="dns"
            title="No runners paired"
            description="Generate a pairing token, then start forgerun with it."
          >
            <template #actions>
              <MButton v-if="canManage" variant="tonal" icon="add_link" @click="pairOpen = true">Pair a runner</MButton>
            </template>
          </MEmptyState>
        </div>

        <div v-else class="mt-3">
          <MTable
            v-if="tokenRows.length"
            :columns="tokenColumns"
            :rows="tokenRows"
            row-key="id"
            :loading="loading"
          >
            <template #cell-created_at="{ row }">
              <span class="text-sm">{{ fmtRelative(String(row.created_at)) }}</span>
            </template>
            <template #cell-expires_at="{ row }">
              <span class="text-sm">{{ fmtRelative(String(row.expires_at)) }}</span>
            </template>
            <template #cell-state="{ row }">
              <MChip :tone="runnerState(row as unknown as PairToken) === 'active' ? 'success' : 'neutral'">
                {{ runnerState(row as unknown as PairToken) }}
              </MChip>
            </template>
            <template #row-actions="{ row }">
              <MIconButton
                v-if="runnerState(row as unknown as PairToken) === 'active'"
                icon="block"
                label="Revoke token"
                @click.stop="revokeToken(row as unknown as PairToken)"
              />
            </template>
          </MTable>
          <MEmptyState
            v-else-if="!loading"
            icon="key"
            title="No pairing tokens"
            description="Pairing tokens are single-use and expire."
          />
        </div>
      </template>
    </MCard>

    <!-- Pairing dialog -->
    <MDialog v-model="pairOpen" title="Pair a runner" max-width="560px">
      <div v-if="!newToken" class="stack">
        <MTextField v-model="pairLabel" label="Label" hint="For your own reference, e.g. build-01" />
        <MTextField v-model="pairMinutes" label="Expires in (minutes)" type="number" hint="Maximum 1440." />
        <MAlert type="info" title="How pairing works">
          Start <span class="mono">forgerun</span> with this token once. The runner exchanges it for a long-term key and
          saves it in its state file; the pairing token is single-use.
        </MAlert>
      </div>
      <div v-else class="stack">
        <MAlert type="success" title="Pairing token created">Copy it now — it is shown only once.</MAlert>
        <div class="rounded-lg bg-surface-container p-3">
          <div class="mono select-all break-all text-sm">{{ newToken.token }}</div>
        </div>
        <pre class="mono overflow-x-auto rounded-lg bg-surface-container p-3 text-xs">forgerun --pair-token {{ newToken.token }} --name my-runner --labels linux</pre>
        <MButton variant="tonal" icon="content_copy" @click="copy(newToken.token)">Copy token</MButton>
      </div>
      <template #actions>
        <MButton variant="text" @click="pairOpen = false; newToken = null; pairOpen = false">Close</MButton>
        <MButton v-if="!newToken" variant="filled" icon="key" :loading="pairBusy" @click="createToken">
          Create token
        </MButton>
      </template>
    </MDialog>

    <!-- Rotate dialog -->
    <MDialog v-model="rotateOpen" title="Rotate runner key">
      <div class="stack">
        <p class="text-sm">
          Rotating invalidates <strong>{{ rotateTarget?.name }}</strong>'s current key immediately. Update the runner's
          state file or config and restart it.
        </p>
        <div v-if="rotatedKey" class="rounded-lg bg-surface-container p-3">
          <div class="muted mb-1 text-xs">New API key (shown once)</div>
          <div class="mono select-all break-all text-sm">{{ rotatedKey }}</div>
          <MButton class="mt-2" variant="tonal" icon="content_copy" @click="copy(rotatedKey)">Copy key</MButton>
        </div>
      </div>
      <template #actions>
        <MButton variant="text" @click="rotateOpen = false">Close</MButton>
        <MButton v-if="!rotatedKey" variant="filled" icon="key" :loading="rotateBusy" @click="rotate">Rotate</MButton>
      </template>
    </MDialog>

    <!-- Confirm runner action -->
    <MDialog :model-value="Boolean(confirmAction)" title="Confirm runner action" @update:model-value="confirmAction = null">
      <p class="text-sm">
        {{ confirmAction?.kind === 'revoke' ? 'Revoke' : 'Delete' }}
        <strong>{{ confirmAction?.runner.name }}</strong>?
        <span v-if="confirmAction?.kind === 'delete'">Its build history stays in the database.</span>
        <span v-else>The runner's key stops working immediately and its jobs are requeued.</span>
      </p>
      <template #actions>
        <MButton variant="text" @click="confirmAction = null">Cancel</MButton>
        <MButton
          variant="filled"
          color="error"
          :loading="actionBusy"
          @click="runAction"
        >
          {{ confirmAction?.kind === 'revoke' ? 'Revoke' : 'Delete' }}
        </MButton>
      </template>
    </MDialog>
  </div>
</template>
