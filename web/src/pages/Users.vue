<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import {
  MAlert,
  MButton,
  MCard,
  MChip,
  MDialog,
  MIconButton,
  MSelect,
  MTable,
  MTextField,
  MSwitch,
  useToast,
} from '@m3ui-vue/m3ui-vue'
import { api, ApiError } from '../api'
import type { User } from '../types'
import { fmtRelative } from '../format'
import { state } from '../store'

const toast = useToast()
const users = ref<User[]>([])
const loading = ref(true)
const error = ref('')

const createOpen = ref(false)
const username = ref('')
const password = ref('')
const role = ref('developer')
const busy = ref(false)

const toDelete = ref<User | null>(null)
const deleting = ref(false)

const roleOptions = [
  { label: 'Viewer', value: 'viewer' },
  { label: 'Developer', value: 'developer' },
  { label: 'Maintainer', value: 'maintainer' },
  { label: 'Admin', value: 'admin' },
]

const rows = computed<Record<string, unknown>[]>(() => users.value.map((u) => ({ ...u })))
const columns = [
  { key: 'username', label: 'User', sortable: true, priority: 1 },
  { key: 'role', label: 'Role', width: '170px', priority: 2 },
  { key: 'auth_provider', label: 'Provider', width: '110px' },
  { key: 'disabled', label: 'Active', width: '100px' },
  { key: 'created_at', label: 'Created', width: '140px' },
]

async function load() {
  loading.value = true
  try {
    const resp = await api.get<{ users: User[] }>('/api/v1/users')
    users.value = resp.users ?? []
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    loading.value = false
  }
}
onMounted(load)

async function create() {
  busy.value = true
  try {
    await api.post('/api/v1/users', {
      username: username.value.trim(),
      password: password.value,
      role: role.value,
    })
    toast.success('User created')
    createOpen.value = false
    username.value = ''
    password.value = ''
    role.value = 'developer'
    await load()
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    busy.value = false
  }
}

async function setRole(u: User, value: unknown) {
  try {
    await api.patch('/api/v1/users/' + u.id, { role: value })
    toast.success(`Role updated for ${u.username}`)
    await load()
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : String(err))
    await load()
  }
}

async function toggleDisabled(u: User, disabled: boolean) {
  try {
    await api.patch('/api/v1/users/' + u.id, { disabled })
    toast.success(disabled ? `${u.username} disabled` : `${u.username} enabled`)
    await load()
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : String(err))
    await load()
  }
}

async function remove() {
  if (!toDelete.value) return
  deleting.value = true
  try {
    await api.del('/api/v1/users/' + toDelete.value.id)
    toast.success('User deleted')
    toDelete.value = null
    await load()
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : String(err))
  } finally {
    deleting.value = false
  }
}
</script>

<template>
  <div class="page">
    <div class="page-header">
      <div>
        <h1 class="page-title">Users</h1>
        <p class="muted mt-1 text-sm">Local accounts and their roles. OIDC users appear after their first sign-in.</p>
      </div>
      <MButton variant="filled" icon="person_add" @click="createOpen = true">Add user</MButton>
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
      >
        <template #cell-username="{ row }">
          <div class="flex items-center gap-2">
            <span class="font-medium">{{ row.username }}</span>
            <MChip v-if="row.id === state.user?.id" icon="person">you</MChip>
          </div>
        </template>
        <template #cell-role="{ row }">
          <MSelect
            :model-value="String(row.role)"
            :options="roleOptions"
            class="min-w-40"
            @update:model-value="(v) => setRole(row as unknown as User, v)"
          />
        </template>
        <template #cell-auth_provider="{ row }">
          <span class="text-sm">{{ row.auth_provider }}</span>
        </template>
        <template #cell-disabled="{ row }">
          <MSwitch
            :model-value="!Boolean(row.disabled)"
            :disabled="row.id === state.user?.id"
            @update:model-value="(v) => toggleDisabled(row as unknown as User, !v)"
          />
        </template>
        <template #cell-created_at="{ row }">
          <span class="text-sm">{{ fmtRelative(String(row.created_at)) }}</span>
        </template>
        <template #row-actions="{ row }">
          <MIconButton
            v-if="row.id !== state.user?.id"
            icon="delete"
            label="Delete user"
            @click.stop="toDelete = row as unknown as User"
          />
        </template>
      </MTable>
    </MCard>

    <MDialog v-model="createOpen" title="Add user">
      <div class="stack">
        <MTextField v-model="username" label="Username" required />
        <MTextField v-model="password" label="Password" type="password" hint="At least 10 characters." required />
        <MSelect v-model="role" label="Role" :options="roleOptions" />
        <MAlert type="info" title="Roles">
          Viewer can read builds; Developer can write recipes and trigger builds; Maintainer also manages runners;
          Admin manages users and settings.
        </MAlert>
      </div>
      <template #actions>
        <MButton variant="text" @click="createOpen = false">Cancel</MButton>
        <MButton variant="filled" icon="person_add" :loading="busy" @click="create">Create</MButton>
      </template>
    </MDialog>

    <MDialog :model-value="Boolean(toDelete)" title="Delete user?" @update:model-value="toDelete = null">
      <p class="text-sm">Delete <strong>{{ toDelete?.username }}</strong>? Their sessions are revoked immediately.</p>
      <template #actions>
        <MButton variant="text" @click="toDelete = null">Cancel</MButton>
        <MButton variant="filled" color="error" :loading="deleting" @click="remove">Delete</MButton>
      </template>
    </MDialog>
  </div>
</template>
