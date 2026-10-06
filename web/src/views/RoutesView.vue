<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { NAlert } from 'naive-ui'
import { CircleAlert } from '@lucide/vue'

import { fetchRoutes, type RouteView } from '../api/client'

const { t } = useI18n()
const routes = ref<RouteView[]>([])
const errorMessage = ref('')

onMounted(async () => {
  try {
    routes.value = await fetchRoutes()
  } catch (error) {
    errorMessage.value = error instanceof Error ? error.message : String(error)
  }
})
</script>

<template>
  <div class="page">
    <n-alert v-if="errorMessage" type="error" :show-icon="true">
      {{ errorMessage }}
    </n-alert>
    <n-alert type="info" :show-icon="true" :bordered="true">
      <template #icon><CircleAlert :size="16" :stroke-width="2" /></template>
      {{ t('routes.pending') }}
    </n-alert>

    <div class="card">
      <table class="grid">
        <thead>
          <tr>
            <th>{{ t('routes.colName') }}</th>
            <th>{{ t('routes.colHosts') }}</th>
            <th>{{ t('routes.colInstances') }}</th>
            <th class="num">{{ t('routes.colPlayers') }}</th>
            <th class="num">{{ t('routes.colEnabled') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="item in routes" :key="item.name">
            <td>{{ item.name }}</td>
            <td class="mono">{{ item.hosts.concat(item.wildcards).join(', ') }}</td>
            <td class="mono muted">{{ item.instances.join(', ') }}</td>
            <td class="num">{{ item.players }}</td>
            <td class="num">
              {{ item.enabled_instances }} / {{ item.instances.length }}
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>
</template>

<style scoped>
.page {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
</style>
