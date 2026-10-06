<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  NConfigProvider,
  NDialogProvider,
  NLoadingBarProvider,
  NMessageProvider,
  darkTheme,
  dateEnUS,
  dateZhCN,
  enUS,
  zhCN,
} from 'naive-ui'

import { themeOverrides, useThemeStore } from './theme'

const { locale } = useI18n()
const theme = useThemeStore()

// naive-ui ships its own translations for component internals (date pickers,
// pagination, empty states), so they must follow the language switcher too.
const naiveLocale = computed(() => (locale.value === 'zh-CN' ? zhCN : enUS))
const naiveDateLocale = computed(() => (locale.value === 'zh-CN' ? dateZhCN : dateEnUS))

// The overrides follow the resolved theme rather than the mode, because "follow
// system" has to re-derive them when the OS setting changes.
const overrides = computed(() => themeOverrides(theme.isDark))
</script>

<template>
  <n-config-provider
    :theme="theme.isDark ? darkTheme : null"
    :locale="naiveLocale"
    :date-locale="naiveDateLocale"
    :theme-overrides="overrides"
  >
    <n-loading-bar-provider>
      <n-message-provider>
        <n-dialog-provider>
          <router-view />
        </n-dialog-provider>
      </n-message-provider>
    </n-loading-bar-provider>
  </n-config-provider>
</template>
