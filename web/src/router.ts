import { createRouter, createWebHistory } from 'vue-router'
import { bootstrap, isAdmin, state } from './store'

const routes = [
  {
    path: '/setup',
    name: 'setup',
    component: () => import('./pages/Setup.vue'),
    meta: { public: true, title: 'Setup' },
  },
  {
    path: '/login',
    name: 'login',
    component: () => import('./pages/Login.vue'),
    meta: { public: true, title: 'Sign in' },
  },
  {
    path: '/',
    component: () => import('./components/AppShell.vue'),
    children: [
      { path: '', name: 'dashboard', component: () => import('./pages/Dashboard.vue'), meta: { title: 'Dashboard' } },
      { path: 'pipelines', name: 'pipelines', component: () => import('./pages/Pipelines.vue'), meta: { title: 'Pipelines' } },
      { path: 'pipelines/new', name: 'pipeline-new', component: () => import('./pages/PipelineEdit.vue'), meta: { title: 'New pipeline' } },
      { path: 'pipelines/:id', name: 'pipeline-edit', component: () => import('./pages/PipelineEdit.vue'), meta: { title: 'Edit pipeline' } },
      { path: 'jobs', name: 'jobs', component: () => import('./pages/Jobs.vue'), meta: { title: 'Builds' } },
      { path: 'jobs/:id', name: 'job', component: () => import('./pages/JobDetail.vue'), meta: { title: 'Build' } },
      { path: 'recipes', name: 'recipes', component: () => import('./pages/Recipes.vue'), meta: { title: 'Recipes' } },
      { path: 'recipes/new', name: 'recipe-new', component: () => import('./pages/RecipeEdit.vue'), meta: { title: 'New recipe' } },
      { path: 'recipes/:id', name: 'recipe-edit', component: () => import('./pages/RecipeEdit.vue'), meta: { title: 'Recipe' } },
      { path: 'attachments', name: 'attachments', component: () => import('./pages/Attachments.vue'), meta: { title: 'Attachments' } },
      { path: 'runners', name: 'runners', component: () => import('./pages/Runners.vue'), meta: { title: 'Runners' } },
      { path: 'users', name: 'users', component: () => import('./pages/Users.vue'), meta: { title: 'Users', adminOnly: true } },
      { path: 'settings', name: 'settings', component: () => import('./pages/Settings.vue'), meta: { title: 'Settings' } },
      { path: 'account', name: 'account', component: () => import('./pages/Account.vue'), meta: { title: 'Account' } },
    ],
  },
  { path: '/:pathMatch(.*)*', redirect: '/' },
]

export const router = createRouter({
  history: createWebHistory(),
  routes,
  scrollBehavior() {
    return { top: 0 }
  },
})

router.beforeEach(async (to) => {
  await bootstrap()
  if (!state.initialized) {
    return to.path === '/setup' ? true : '/setup'
  }
  if (to.path === '/setup') {
    return state.user ? '/' : '/login'
  }
  if (to.meta.public) {
    return state.user ? '/' : true
  }
  if (!state.user) {
    return { path: '/login', query: to.fullPath === '/' ? undefined : { next: to.fullPath } }
  }
  if (to.meta.adminOnly && !isAdmin(state.user.role)) {
    return '/'
  }
  return true
})

router.afterEach((to) => {
  const title = (to.meta.title as string | undefined) ?? 'ForgeCI'
  document.title = `${title} · ForgeCI`
})

// After an OIDC callback the server redirects to the original page; refresh
// the cached identity on the next navigation.
export function refreshAuth() {
  state.user = null
}
