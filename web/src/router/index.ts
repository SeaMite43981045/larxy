import { createRouter, createWebHistory } from 'vue-router'

import AppLayout from '../layouts/AppLayout.vue'
import DashboardView from '../views/DashboardView.vue'
import InstancesView from '../views/InstancesView.vue'
import LoginView from '../views/LoginView.vue'
import LogsView from '../views/LogsView.vue'
import RoutesView from '../views/RoutesView.vue'
import SettingsView from '../views/SettingsView.vue'
import UsersView from '../views/UsersView.vue'
import { useAuthStore } from '../stores/auth'

declare module 'vue-router' {
  interface RouteMeta {
    /** Pages reachable without a session. */
    public?: boolean
    /**
     * The permission this page needs.
     *
     * The server enforces this again on every request; the meta is so a page the
     * account cannot use is never reachable by typing its URL, rather than
     * rendering and then filling with errors.
     */
    permission?: string
  }
}

export const router = createRouter({
  // History mode: the Go server falls back to index.html for unknown paths, so
  // deep links survive a hard refresh.
  history: createWebHistory(),
  routes: [
    {
      path: '/login',
      name: 'login',
      component: LoginView,
      meta: { public: true },
    },
    {
      path: '/',
      component: AppLayout,
      children: [
        {
          path: '',
          name: 'dashboard',
          component: DashboardView,
          meta: { permission: 'dashboard.view' },
        },
        // The selected instance is part of the URL, not just remembered state, so
        // a link can be shared and the back button behaves. The remembered value
        // only decides where an unqualified /instances lands.
        {
          path: 'instances/:name?',
          name: 'instances',
          component: InstancesView,
          meta: { permission: 'instances.view' },
        },
        {
          path: 'routes',
          name: 'routes',
          component: RoutesView,
          meta: { permission: 'routes.view' },
        },
        { path: 'users', name: 'users', component: UsersView, meta: { permission: 'users.view' } },
        { path: 'logs', name: 'logs', component: LogsView, meta: { permission: 'logs.view' } },
        // Changing your own password needs a session, not a particular permission.
        { path: 'settings', name: 'settings', component: SettingsView },
      ],
    },
    // Anything unknown belongs to the SPA shell.
    { path: '/:pathMatch(.*)*', redirect: '/' },
  ],
})

router.beforeEach(async (to) => {
  const auth = useAuthStore()

  // Resolve the session once per page load, before the first guard decision.
  if (!auth.initialised) {
    await auth.refresh()
  }

  if (!to.meta.public && !auth.user) {
    return { name: 'login', query: { redirect: to.fullPath } }
  }
  if (to.name === 'login' && auth.user) {
    return { name: 'dashboard' }
  }

  if (to.meta.permission && !auth.can(to.meta.permission)) {
    // Sent to the dashboard rather than shown a refusal: the page is not theirs,
    // and there is a useful page they can reach.
    return { name: auth.can('dashboard.view') ? 'dashboard' : 'settings' }
  }

  return true
})
