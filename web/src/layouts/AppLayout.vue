<script setup lang="ts">
import { computed, h, onMounted, ref } from 'vue'
import type { Component } from 'vue'
import { RouterLink, RouterView, useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { NButton, NDropdown, NSelect, NSpace } from 'naive-ui'
import {
  Check,
  LayoutDashboard,
  LogOut,
  Monitor,
  Moon,
  Route as RouteIcon,
  ScrollText,
  Server,
  Settings,
  Sun,
  Users,
} from '@lucide/vue'

import { fetchStatus, type StatusResponse } from '../api/client'
import { setLocale, type AppLocale } from '../i18n'
import { useAuthStore } from '../stores/auth'
import { THEME_MODES, useThemeStore, type ThemeMode } from '../theme'

const { t, locale } = useI18n()
const auth = useAuthStore()
const theme = useThemeStore()
const route = useRoute()
const router = useRouter()

// Each entry names the permission its page needs, and the list is filtered by
// what the account holds. Entries without a permission are always shown, which is
// how the settings page works: it only ever changes your own password.
const allNav = computed(() => [
  { name: 'dashboard', label: t('nav.dashboard'), icon: LayoutDashboard, permission: 'dashboard.view' },
  { name: 'instances', label: t('nav.instances'), icon: Server, permission: 'instances.view' },
  { name: 'routes', label: t('nav.routes'), icon: RouteIcon, permission: 'routes.view' },
  { name: 'users', label: t('nav.users'), icon: Users, permission: 'users.view' },
  { name: 'logs', label: t('nav.logs'), icon: ScrollText, permission: 'logs.view' },
  { name: 'settings', label: t('nav.settings'), icon: Settings },
])

const nav = computed(() => allNav.value.filter((item) => !item.permission || auth.can(item.permission)))

const activeName = computed(() => (route.name === 'instances' ? 'instances' : String(route.name ?? '')))
const pageTitle = computed(() => nav.value.find((item) => item.name === activeName.value)?.label ?? '')

const localeOptions = [
  { label: '简体中文', value: 'zh-CN' },
  { label: 'English', value: 'en-US' },
]

const currentLocale = computed({
  get: () => locale.value,
  set: (value: string) => setLocale(value as AppLocale),
})

const themeIcons: Record<ThemeMode, Component> = { system: Monitor, light: Sun, dark: Moon }
const themeLabel = computed(() => t(`theme.${theme.mode}`))

/**
 * Theme options for the dropdown.
 *
 * The active mode is shown with a check rather than by hiding the others, so the
 * menu always reads as "three choices, one of which is current" and the control
 * no longer cycles blindly through the states on every click.
 */
const themeOptions = computed(() =>
  THEME_MODES.map((mode) => ({
    key: mode,
    label: t(`theme.${mode}`),
    icon: () => h(theme.mode === mode ? Check : themeIcons[mode], { size: 15, strokeWidth: 2 }),
  })),
)

function handleThemeSelect(key: string): void {
  theme.setMode(key as ThemeMode)
}

// The sidebar footer reports the real listener, so it is fetched rather than
// hard-coded. A failure is not worth surfacing here; the dashboard explains it.
const status = ref<StatusResponse | null>(null)
onMounted(async () => {
  try {
    status.value = await fetchStatus()
  } catch {
    status.value = null
  }
})

async function handleSignOut(): Promise<void> {
  await auth.signOut()
  await router.replace({ name: 'login' })
}
</script>

<template>
  <div class="app">
    <aside class="side">
      <div class="brand">
        <span class="mark"><RouteIcon :size="14" :stroke-width="2" /></span>
        <span class="brandname">{{ t('app.name') }}</span>
      </div>

      <nav class="nav">
        <router-link
          v-for="item in nav"
          :key="item.name"
          :to="{ name: item.name }"
          :class="{ on: activeName === item.name }"
        >
          <component :is="item.icon" :size="16" :stroke-width="2" />
          <span>{{ item.label }}</span>
        </router-link>
      </nav>

      <div class="side-foot">
        <template v-if="status?.data_plane?.enabled">
          <div>{{ status.data_plane.listeners.join(', ') }}</div>
          <div class="faint">{{ status.version }}</div>
        </template>
        <template v-else>
          <div class="faint">{{ t('app.tagline') }}</div>
        </template>
      </div>
    </aside>

    <div class="main">
      <header class="top">
        <h1>{{ pageTitle }}</h1>
        <n-space align="center" :size="6">
          <n-dropdown
            trigger="click"
            :options="themeOptions"
            :value="theme.mode"
            @select="handleThemeSelect"
          >
            <n-button quaternary size="small" :title="t('theme.label')">
              <template #icon>
                <component :is="themeIcons[theme.mode]" :size="15" :stroke-width="2" />
              </template>
              {{ themeLabel }}
            </n-button>
          </n-dropdown>
          <n-select
            v-model:value="currentLocale"
            :options="localeOptions"
            size="small"
            style="width: 124px"
            :aria-label="t('common.language')"
          />
          <span class="divider" />
          <span class="who">
            <span class="avatar">A</span>
            <span class="muted">{{ auth.user?.username }}</span>
          </span>
          <n-button quaternary size="small" :title="t('auth.signOut')" @click="handleSignOut">
            <template #icon><LogOut :size="15" :stroke-width="2" /></template>
          </n-button>
        </n-space>
      </header>

      <main class="content">
        <router-view />
      </main>
    </div>
  </div>
</template>

<style scoped>
.app {
  display: flex;
  min-height: 100vh;
}

.side {
  width: 216px;
  flex: 0 0 216px;
  padding: 18px 12px;
  background: var(--side-bg);
  border-right: 1px solid var(--border);
  display: flex;
  flex-direction: column;
  gap: 24px;
}

.brand {
  display: flex;
  align-items: center;
  gap: 9px;
  padding: 0 8px;
}

.brand .mark {
  width: 22px;
  height: 22px;
  border-radius: 2px;
  background: var(--accent);
  color: var(--on-accent);
  display: grid;
  place-items: center;
  flex: 0 0 auto;
}

.brandname {
  font-size: 13.5px;
  font-weight: 600;
  letter-spacing: -0.01em;
}

.nav {
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.nav a {
  display: flex;
  align-items: center;
  gap: 9px;
  padding: 7px 8px;
  border-radius: 2px;
  color: var(--text-2);
  text-decoration: none;
  font-size: 13px;
}

.nav a:hover {
  background: var(--hover);
  color: var(--text);
}

.nav a.on {
  background: var(--hover);
  color: var(--text);
  font-weight: 500;
}

.nav a.on :deep(svg) {
  color: var(--accent-text);
}

.side-foot {
  margin-top: auto;
  padding: 0 8px;
  font-size: 11px;
  color: var(--text-2);
  line-height: 1.8;
  font-family: var(--mono);
}

.faint {
  color: var(--text-3);
}

.main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}

.top {
  height: 52px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 0 24px;
  border-bottom: 1px solid var(--border);
}

.top h1 {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  letter-spacing: -0.01em;
}

.divider {
  width: 1px;
  height: 18px;
  background: var(--border);
  margin: 0 6px;
}

.who {
  display: flex;
  align-items: center;
  gap: 7px;
  font-size: 12.5px;
}

.avatar {
  width: 22px;
  height: 22px;
  border-radius: 50%;
  background: var(--accent);
  color: var(--on-accent);
  font-size: 11px;
  font-weight: 600;
  display: grid;
  place-items: center;
}

.muted {
  color: var(--text-2);
}

/* Full width on purpose: capping the content left a band of empty space on the
   right of a wide window, which was the first thing to look wrong. */
.content {
  flex: 1;
  padding: 22px 24px 40px;
  min-width: 0;
}

@media (max-width: 900px) {
  .side {
    display: none;
  }
}
</style>
