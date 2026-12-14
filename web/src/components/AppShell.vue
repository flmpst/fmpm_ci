<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  MButton,
  MDialog,
  MIcon,
  MIconButton,
  MNavigationDrawer,
  MTopAppBar,
  type DrawerSection,
} from '@m3ui-vue/m3ui-vue'
import { logout, state, isAdmin, isMaintainer } from '../store'

const route = useRoute()
const router = useRouter()
// The M3UI theme composable only exposes a debounced three-state cycle; the
// app deliberately uses a direct light/dark switch and persists the same key
// the pre-paint script in index.html reads.
const isDark = ref(document.documentElement.classList.contains('dark'))

function toggleTheme() {
  const dark = !isDark.value
  document.documentElement.classList.toggle('dark', dark)
  try {
    localStorage.setItem('m3-theme', dark ? 'dark' : 'light')
  } catch {
    /* private mode */
  }
  isDark.value = dark
}

const mobileOpen = ref(false)
const accountOpen = ref(false)
const drawerOpen = ref(true)

const active = computed(() => {
  const p = route.path
  if (p === '/') return '/'
  const base = '/' + p.split('/')[1]
  return base
})

const sections = computed<DrawerSection[]>(() => {
  const out: DrawerSection[] = [
    {
      title: 'Build',
      items: [
        { value: '/', label: 'Dashboard', icon: 'dashboard', to: '/' },
        { value: '/pipelines', label: 'Pipelines', icon: 'route', to: '/pipelines' },
        { value: '/jobs', label: 'Builds', icon: 'build', to: '/jobs' },
        { value: '/recipes', label: 'Recipes', icon: 'description', to: '/recipes' },
        { value: '/attachments', label: 'Attachments', icon: 'attach_file', to: '/attachments' },
      ],
    },
    {
      title: 'Infrastructure',
      items: [
        { value: '/runners', label: 'Runners', icon: 'dns', to: '/runners' },
        { value: '/settings', label: 'Settings', icon: 'settings', to: '/settings' },
      ],
    },
  ]
  if (isAdmin(state.user?.role)) {
    out.push({
      title: 'Administration',
      items: [{ value: '/users', label: 'Users', icon: 'group', to: '/users' }],
    })
  }
  return out
})

const title = computed(() => (route.meta.title as string | undefined) ?? 'ForgeCI')

function navigate(_value: string | number) {
  mobileOpen.value = false
}

async function doLogout() {
  accountOpen.value = false
  await logout()
  router.push('/login')
}

function go(path: string) {
  accountOpen.value = false
  router.push(path)
}
</script>

<template>
  <div class="flex h-full min-h-screen bg-surface">
    <!-- Permanent navigation on wide screens -->
    <MNavigationDrawer
      v-model="drawerOpen"
      :sections="sections"
      :selected="active"
      :modal="false"
      title="ForgeCI"
      class="hidden shrink-0 border-e border-outline-variant md:flex"
      @select="navigate"
    >
      <template #header>
        <div class="flex items-center gap-3 px-6 py-5">
          <span class="grid h-10 w-10 place-items-center rounded-xl bg-primary text-on-primary">
            <MIcon name="factory" :size="24" />
          </span>
          <div>
            <div class="text-lg font-medium leading-tight">ForgeCI</div>
            <div class="text-xs text-on-surface-variant">recipe-driven builds</div>
          </div>
        </div>
      </template>
      <template #footer>
        <div class="border-t border-outline-variant px-6 py-4 text-xs text-on-surface-variant">
          <div class="flex items-center gap-2">
            <MIcon name="person" :size="16" />
            <span class="truncate">{{ state.user?.username }}</span>
            <span class="rounded-full bg-surface-container-highest px-2 py-0.5">{{ state.user?.role }}</span>
          </div>
        </div>
      </template>
    </MNavigationDrawer>

    <div class="flex min-w-0 flex-1 flex-col">
      <MTopAppBar :title="title" variant="small" bordered>
        <template #navigation>
          <MIconButton icon="menu" label="Open navigation" class="md:hidden" @click="mobileOpen = true" />
        </template>
        <template #actions>
          <button
            id="theme-toggle"
            type="button"
            class="inline-flex h-10 w-10 items-center justify-center rounded-full text-on-surface-variant transition-colors hover:bg-on-surface/10"
            :aria-label="isDark ? 'Switch to light theme' : 'Switch to dark theme'"
            @click="toggleTheme"
          >
            <MIcon :name="isDark ? 'light_mode' : 'dark_mode'" :size="24" />
          </button>
          <MIconButton icon="account_circle" label="Account" @click="accountOpen = true" />
        </template>
      </MTopAppBar>

      <main class="min-h-0 flex-1 overflow-y-auto">
        <RouterView :key="route.fullPath" />
      </main>
    </div>

    <!-- Modal navigation on narrow screens -->
    <MNavigationDrawer
      v-model="mobileOpen"
      :sections="sections"
      :selected="active"
      modal
      title="ForgeCI"
      @select="navigate"
    />

    <MDialog v-model="accountOpen" title="Account">
      <div class="stack">
        <div class="flex items-center gap-3">
          <span class="grid h-12 w-12 place-items-center rounded-full bg-primary-container text-on-primary-container">
            <MIcon name="person" :size="26" />
          </span>
          <div>
            <div class="text-base font-medium">{{ state.user?.username }}</div>
            <div class="text-sm text-on-surface-variant">
              {{ state.user?.role }} · {{ state.user?.auth_provider }}
            </div>
          </div>
        </div>
        <div class="flex flex-wrap gap-2">
          <MButton variant="tonal" icon="manage_accounts" @click="go('/account')">Password & sessions</MButton>
          <MButton variant="text" icon="settings" @click="go('/settings')">Settings</MButton>
        </div>
      </div>
      <template #actions>
        <MButton variant="text" @click="accountOpen = false">Close</MButton>
        <MButton variant="filled" icon="logout" @click="doLogout">Sign out</MButton>
      </template>
    </MDialog>
  </div>
</template>
