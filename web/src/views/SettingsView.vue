<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { NAlert } from 'naive-ui'
import { CircleAlert } from '@lucide/vue'

const { t } = useI18n()
</script>

<template>
  <n-alert type="info" :show-icon="true" :bordered="true">
    <template #icon><CircleAlert :size="16" :stroke-width="2" /></template>
    {{ t('settings.pending') }}
  </n-alert>
</template>
