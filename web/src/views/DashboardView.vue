<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  NAlert,
  NButton,
  NCard,
  NDescriptions,
  NDescriptionsItem,
  NSpace,
  NSpin,
  NTag,
  NText,
} from 'naive-ui'

import { fetchStatus, type StatusResponse } from '../api/client'

const { t } = useI18n()

const loading = ref(true)
const errorMessage = ref('')
const status = ref<StatusResponse | null>(null)

async function load(): Promise<void> {
  loading.value = true
  errorMessage.value = ''
  try {
    status.value = await fetchStatus()
  } catch (error) {
    errorMessage.value = error instanceof Error ? error.message : String(error)
  } finally {
    loading.value = false
  }
}

onMounted(load)

function formatUptime(seconds: number): string {
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  const secs = seconds % 60
  const parts: string[] = []
  if (days > 0) parts.push(`${days}d`)
  if (hours > 0) parts.push(`${hours}h`)
  if (minutes > 0) parts.push(`${minutes}m`)
  parts.push(`${secs}s`)
  return parts.join(' ')
}
</script>

<template>
  <n-space vertical :size="16">
    <n-card :title="t('dashboard.title')">
      <template #header-extra>
        <n-button size="small" :loading="loading" @click="load">
          {{ t('common.refresh') }}
        </n-button>
      </template>

      <n-alert v-if="errorMessage" type="error" :show-icon="true" class="block">
        {{ t('dashboard.loadFailed') }}: {{ errorMessage }}
      </n-alert>

      <n-spin :show="loading">
        <n-descriptions v-if="status" bordered :column="1" size="small">
          <n-descriptions-item :label="t('dashboard.version')">
            {{ status.version }} ({{ status.commit }})
          </n-descriptions-item>
          <n-descriptions-item :label="t('dashboard.uptime')">
            {{ formatUptime(status.uptime_seconds) }}
          </n-descriptions-item>
          <n-descriptions-item :label="t('dashboard.runtime')">
            {{ status.go_version }}
          </n-descriptions-item>
          <n-descriptions-item :label="t('dashboard.platform')">
            {{ status.os }}/{{ status.arch }}
          </n-descriptions-item>
          <n-descriptions-item :label="t('dashboard.panelBind')">
            {{ status.panel.bind }}
          </n-descriptions-item>
          <n-descriptions-item :label="t('dashboard.scheme')">
            {{ status.panel.scheme }}
          </n-descriptions-item>
          <n-descriptions-item :label="t('dashboard.clientIp')">
            {{ status.panel.client_ip }}
            <n-tag v-if="status.panel.behind_trusted_proxy" size="small" type="info" class="tag">
              {{ t('dashboard.behindProxy') }}
            </n-tag>
          </n-descriptions-item>
          <n-descriptions-item :label="t('dashboard.databasePath')">
            {{ status.database.path }}
          </n-descriptions-item>
          <n-descriptions-item :label="t('dashboard.dashboardBuilt')">
            <n-tag size="small" :type="status.dashboard_built ? 'success' : 'warning'">
              {{ status.dashboard_built ? t('common.yes') : t('common.no') }}
            </n-tag>
          </n-descriptions-item>
          <n-descriptions-item :label="t('dashboard.dataPlane')">
            <n-tag size="small" :type="status.data_plane_enabled ? 'success' : 'default'">
              {{ status.data_plane_enabled ? t('common.yes') : t('dashboard.dataPlaneDisabled') }}
            </n-tag>
          </n-descriptions-item>
        </n-descriptions>
      </n-spin>
    </n-card>

    <n-alert v-if="status && !status.dashboard_built" type="warning" :show-icon="true">
      <n-text strong>{{ t('dashboard.placeholderTitle') }}</n-text>
      <br />
      {{ t('dashboard.placeholderBody') }}
    </n-alert>

    <n-alert v-if="status && !status.data_plane_enabled" type="info" :show-icon="true">
      <n-text strong>{{ t('dashboard.dataPlaneNotice') }}</n-text>
      <br />
      {{ t('dashboard.dataPlaneNoticeBody') }}
    </n-alert>
  </n-space>
</template>

<style scoped>
.block {
  margin-bottom: 16px;
}

.tag {
  margin-left: 8px;
}
</style>
