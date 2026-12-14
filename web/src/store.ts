import { reactive } from 'vue'
import { api, ApiError } from './api'
import type { User } from './types'

interface AppState {
  ready: boolean
  initialized: boolean
  authConfig: { builtin_enabled: boolean; oidc_enabled: boolean; oidc_login_url: string }
  user: User | null
}

export const state = reactive<AppState>({
  ready: false,
  initialized: true,
  authConfig: { builtin_enabled: true, oidc_enabled: false, oidc_login_url: '/api/v1/auth/oidc/login' },
  user: null,
})

let bootstrapPromise: Promise<void> | null = null

export function bootstrap(): Promise<void> {
  if (!bootstrapPromise) {
    bootstrapPromise = (async () => {
      try {
        const status = await api.get<{
          initialized: boolean
          builtin_enabled: boolean
          oidc_enabled: boolean
        }>('/api/v1/setup/status')
        state.initialized = status.initialized
        state.authConfig = {
          builtin_enabled: status.builtin_enabled,
          oidc_enabled: status.oidc_enabled,
          oidc_login_url: '/api/v1/auth/oidc/login',
        }
        if (status.initialized) {
          try {
            const me = await api.get<{ user: User }>('/api/v1/auth/me')
            state.user = me.user
          } catch (err) {
            if (!(err instanceof ApiError) || err.status !== 401) throw err
            state.user = null
          }
        }
      } finally {
        state.ready = true
      }
    })()
  }
  return bootstrapPromise
}

/** Forget cached bootstrap data (after login/logout/setup). */
export function resetBootstrap() {
  bootstrapPromise = null
}

export async function login(username: string, password: string) {
  const resp = await api.post<{ user: User }>('/api/v1/auth/login', { username, password })
  state.user = resp.user
  state.initialized = true
}

export async function logout() {
  await api.post('/api/v1/auth/logout')
  state.user = null
  resetBootstrap()
}

export function canWrite(role: string | undefined): boolean {
  return role === 'admin' || role === 'maintainer' || role === 'developer'
}

export function isAdmin(role: string | undefined): boolean {
  return role === 'admin'
}

export function isMaintainer(role: string | undefined): boolean {
  return role === 'admin' || role === 'maintainer'
}
