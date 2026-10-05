<script setup lang="ts">
import { computed } from 'vue'
import { RouterView, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { NButton, NLayout, NLayoutContent, NLayoutHeader, NSelect, NSpace, NText } from 'naive-ui'

import { useAuthStore } from '../stores/auth'
import { setLocale, type AppLocale } from '../i18n'

const { t, locale } = useI18n()
const auth = useAuthStore()
const router = useRouter()

const localeOptions = [
  { label: '简体中文', value: 'zh-CN' },
  { label: 'English', value: 'en-US' },
]

const currentLocale = computed({
  get: () => locale.value,
  set: (value: string) => setLocale(value as AppLocale),
})

async function handleSignOut(): Promise<void> {
  await auth.signOut()
  await router.replace({ name: 'login' })
}
</script>

<template>
  <n-layout position="absolute">
    <n-layout-header bordered class="header">
      <div class="brand">
        <strong>{{ t('app.name') }}</strong>
        <n-text depth="3">{{ t('app.tagline') }}</n-text>
      </div>
      <n-space align="center" :size="12">
        <n-select
          v-model:value="currentLocale"
          :options="localeOptions"
          size="small"
          style="width: 132px"
          :aria-label="t('common.language')"
        />
        <n-text v-if="auth.user" depth="3">{{ auth.user.username }}</n-text>
        <n-button size="small" quaternary @click="handleSignOut">
          {{ t('auth.signOut') }}
        </n-button>
      </n-space>
    </n-layout-header>
    <n-layout-content class="content">
      <router-view />
    </n-layout-content>
  </n-layout>
</template>

<style scoped>
.header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 12px 24px;
}

.brand {
  display: flex;
  flex-direction: column;
  line-height: 1.35;
}

.content {
  padding: 24px;
  background: transparent;
}
</style>
