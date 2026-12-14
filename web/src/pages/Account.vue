<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { MAlert, MButton, MCard, MDivider, MIconButton, MTable, MTextField, useToast } from '@m3ui-vue/m3ui-vue'
import { api, ApiError } from '../api'
import type { SessionInfo } from '../types'
import { fmtRelative, fmtTime } from '../format'
import { state } from '../store'

const toast = useToast()
const oldPassword = ref('')
const newPassword = ref('')
const confirm = ref('')
const busy = ref(false)
const error = ref('')

const sessions = ref<SessionInfo[]>([])
const loadingSessions = ref(true)

const sessionRows = ref<Record<string, unknown>[]>([])

async function loadSessions() {
  loadingSessions.value = true
  try {
    const resp = await api.get<{ sessions: SessionInfo[] }>('/api/v1/auth/sessions')
    sessions.value = resp.sessions ?? []
    sessionRows.value = sessions.value.map((s) => ({ ...s }))
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    loadingSessions.value = false
  }
}
onMounted(loadSessions)

async function changePassword() {
  error.value = ''
  if (newPassword.value !== confirm.value) {
    error.value = 'New passwords do not match.'
    return
  }
  busy.value = true
  try {
    await api.post('/api/v1/auth/password', {
      old_password: oldPassword.value,
      new_password: newPassword.value,
    })
    toast.success('Password changed; other sessions were signed out')
    oldPassword.value = ''
    newPassword.value = ''
    confirm.value = ''
    await loadSessions()
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    busy.value = false
  }
}

async function revokeSession(s: SessionInfo) {
  try {
    await api.del('/api/v1/auth/sessions/' + s.id)
    toast.success('Session revoked')
    await loadSessions()
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : String(err))
  }
}

const columns = [
  { key: 'created_at', label: 'Signed in', width: '180px' },
  { key: 'expires_at', label: 'Expires', width: '180px' },
  { key: 'current', label: 'This device', width: '130px' },
]
</script>

<template>
  <div class="page max-w-3xl">
    <div class="page-header">
      <div>
        <h1 class="page-title">Account</h1>
        <p class="muted mt-1 text-sm">{{ state.user?.username }} · {{ state.user?.role }}</p>
      </div>
      <MButton variant="text" icon="arrow_back" to="/">Dashboard</MButton>
    </div>

    <MAlert v-if="error" type="error" :title="error" closeable class="mb-4" @close="error = ''" />

    <div class="stack">
      <MCard v-if="state.user?.auth_provider === 'builtin'" variant="outlined" title="Change password">
        <form class="grid gap-4 sm:grid-cols-2" @submit.prevent="changePassword">
          <MTextField v-model="oldPassword" label="Current password" type="password" autocomplete="current-password" class="sm:col-span-2" />
          <MTextField v-model="newPassword" label="New password" type="password" autocomplete="new-password" />
          <MTextField v-model="confirm" label="Confirm new password" type="password" autocomplete="new-password" />
          <div class="sm:col-span-2">
            <MButton type="submit" variant="filled" icon="lock_reset" :loading="busy">Update password</MButton>
          </div>
        </form>
      </MCard>
      <MAlert
        v-else
        type="info"
        title="Managed by your identity provider"
      >
        This account signs in through OIDC; change your password with your provider.
      </MAlert>

      <MCard variant="outlined" title="Sessions">
        <template #default>
          <MTable
            v-if="sessionRows.length"
            :columns="columns"
            :rows="sessionRows"
            row-key="id"
            :loading="loadingSessions"
          >
            <template #cell-created_at="{ row }">
              <span class="text-sm">{{ fmtTime(String(row.created_at)) }}</span>
            </template>
            <template #cell-expires_at="{ row }">
              <span class="text-sm">{{ fmtRelative(String(row.expires_at)) }}</span>
            </template>
            <template #cell-current="{ row }">
              <span v-if="row.current" class="text-sm font-medium text-primary">Current</span>
              <span v-else class="muted text-sm">—</span>
            </template>
            <template #row-actions="{ row }">
              <MIconButton
                v-if="!row.current"
                icon="logout"
                label="Revoke session"
                @click="revokeSession(row as unknown as SessionInfo)"
              />
            </template>
          </MTable>
          <MDivider class="my-3" />
          <MButton variant="outlined" icon="refresh" :loading="loadingSessions" @click="loadSessions">
            Refresh sessions
          </MButton>
        </template>
      </MCard>
    </div>
  </div>
</template>
