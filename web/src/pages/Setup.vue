<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { MAlert, MButton, MCard, MIcon, MTextField } from '@m3ui-vue/m3ui-vue'
import { api, ApiError } from '../api'
import { login, resetBootstrap, state } from '../store'

const router = useRouter()
const username = ref('admin')
const password = ref('')
const confirm = ref('')
const busy = ref(false)
const error = ref('')

async function submit() {
  error.value = ''
  if (password.value !== confirm.value) {
    error.value = 'Passwords do not match.'
    return
  }
  busy.value = true
  try {
    await api.post('/api/v1/setup', { username: username.value.trim(), password: password.value })
    resetBootstrap()
    await login(username.value.trim(), password.value)
    state.initialized = true
    router.replace('/')
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="grid min-h-screen place-items-center bg-surface-container p-4">
    <div class="w-full max-w-md">
      <div class="mb-6 flex flex-col items-center gap-3 text-center">
        <span class="grid h-16 w-16 place-items-center rounded-2xl bg-primary text-on-primary">
          <MIcon name="factory" :size="34" />
        </span>
        <div>
          <h1 class="text-2xl font-medium">Welcome to ForgeCI</h1>
          <p class="muted mt-1 text-sm">Create the first administrator account. There is no default password.</p>
        </div>
      </div>

      <MCard variant="elevated">
        <form class="stack" @submit.prevent="submit">
          <MTextField v-model="username" label="Username" autocomplete="username" required />
          <MTextField
            v-model="password"
            label="Password"
            type="password"
            autocomplete="new-password"
            hint="At least 10 characters, with letters and digits."
            required
          />
          <MTextField
            v-model="confirm"
            label="Confirm password"
            type="password"
            autocomplete="new-password"
            required
          />
          <MAlert v-if="error" type="error" :title="error" closeable @close="error = ''" />
          <MButton type="submit" variant="filled" icon="rocket_launch" :loading="busy" :disabled="busy">
            Create administrator
          </MButton>
        </form>
      </MCard>

      <p class="muted mt-4 text-center text-xs">
        The account is stored locally using Argon2id. You can connect an OIDC provider later in Settings.
      </p>
    </div>
  </div>
</template>
