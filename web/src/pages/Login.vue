<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { MAlert, MButton, MCard, MDivider, MIcon, MTextField } from '@m3ui-vue/m3ui-vue'
import { ApiError } from '../api'
import { login, state } from '../store'

const router = useRouter()
const route = useRoute()
const username = ref('')
const password = ref('')
const busy = ref(false)
const error = ref('')

onMounted(() => {
  const ssoError = route.query.oidc_error
  if (typeof ssoError === 'string' && ssoError) error.value = ssoError
})

async function submit() {
  error.value = ''
  busy.value = true
  try {
    await login(username.value.trim(), password.value)
    const next = typeof route.query.next === 'string' ? route.query.next : '/'
    router.replace(next.startsWith('/') ? next : '/')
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
          <h1 class="text-2xl font-medium">Sign in to ForgeCI</h1>
          <p class="muted mt-1 text-sm">Build pipelines for LFS, kernels and custom sources.</p>
        </div>
      </div>

      <MCard variant="elevated">
        <form v-if="state.authConfig.builtin_enabled" class="stack" @submit.prevent="submit">
          <MTextField v-model="username" label="Username" autocomplete="username" required />
          <MTextField v-model="password" label="Password" type="password" autocomplete="current-password" required />
          <MAlert v-if="error" type="error" :title="error" closeable @close="error = ''" />
          <MButton type="submit" variant="filled" icon="login" :loading="busy" :disabled="busy">Sign in</MButton>
        </form>
        <MAlert v-else type="info" title="Built-in login is disabled">Use your single sign-on provider to continue.</MAlert>

        <template v-if="state.authConfig.oidc_enabled">
          <MDivider class="my-4" />
          <MButton
            variant="outlined"
            icon="passkey"
            href="/api/v1/auth/oidc/login"
            class="w-full"
          >
            Sign in with SSO
          </MButton>
        </template>
      </MCard>
    </div>
  </div>
</template>
