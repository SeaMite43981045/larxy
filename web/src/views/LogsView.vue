<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { NAlert, NButton, NInput, NSelect, NSpace, NTag } from 'naive-ui'
import { CircleAlert, RefreshCw } from '@lucide/vue'

import { fetchLogs, type SessionLog } from '../api/client'

const { t } = useI18n()

const PAGE_SIZE = 50

const logs = ref<SessionLog[]>([])
const total = ref(0)
const results = ref<string[]>([])
const loading = ref(false)
const errorMessage = ref('')
const offset = ref(0)

const filters = reactive({ result: '', player: '', host: '' })

const retentionDays = 7

const resultOptions = computed(() => [
  { label: t('logs.allResults'), value: '' },
  ...results.value.map((value) => ({ label: resultLabel(value), value })),
])

const page = computed(() => Math.floor(offset.value / PAGE_SIZE) + 1)
const lastPage = computed(() => Math.max(1, Math.ceil(total.value / PAGE_SIZE)))
const canGoBack = computed(() => offset.value > 0)
const canGoForward = computed(() => offset.value + PAGE_SIZE < total.value)

/**
 * Applies the filters and starts again from the first page.
 *
 * Changing a filter while on page 4 would otherwise show the fourth page of a
 * smaller result, which looks like the filter found something it did not.
 */
async function applyFilters(): Promise<void> {
  offset.value = 0
  await load()
}

async function load(): Promise<void> {
  loading.value = true
  try {
    const payload = await fetchLogs({
      result: filters.result,
      player: filters.player.trim(),
      host: filters.host.trim(),
      limit: PAGE_SIZE,
      offset: offset.value,
    })
    logs.value = payload.logs
    total.value = payload.total
    results.value = payload.results
    errorMessage.value = ''
  } catch (error) {
    errorMessage.value = error instanceof Error ? error.message : String(error)
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  void load()
})

function step(direction: number): void {
  offset.value = Math.max(0, offset.value + direction * PAGE_SIZE)
  void load()
}

function resetFilters(): void {
  filters.result = ''
  filters.player = ''
  filters.host = ''
  void applyFilters()
}

function resultLabel(value: string): string {
  // A value this build does not know about is shown as it is stored rather than
  // hidden: a row that exists should never look like it has no outcome.
  const key = `logs.result.${value}`
  const label = t(key)
  return label === key ? value : label
}

function resultType(value: string): 'default' | 'success' | 'warning' | 'error' {
  switch (value) {
    case 'ok':
      return 'success'
    case 'closed':
      return 'default'
    case 'maintenance':
      return 'warning'
    case 'error':
      return 'error'
    default:
      // no_route and no_backend are misconfigurations rather than faults, but they
      // are the rows an operator is usually looking for.
      return 'warning'
  }
}

function formatTime(value: string): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return date.toLocaleString()
}

function formatDuration(ms: number): string {
  if (ms < 1000) return `${ms} ms`
  const seconds = Math.floor(ms / 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(Math.floor(seconds / 3600))}:${pad(Math.floor((seconds % 3600) / 60))}:${pad(seconds % 60)}`
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  const units = ['KB', 'MB', 'GB', 'TB']
  let value = bytes / 1024
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit++
  }
  return `${value.toFixed(value >= 10 ? 0 : 1)} ${units[unit]}`
}

function intentLabel(intent: number): string {
  switch (intent) {
    case 1:
      return 'status'
    case 2:
      return 'login'
    case 3:
      return 'transfer'
    default:
      return String(intent)
  }
}
</script>

<template>
  <n-space vertical :size="16">
    <n-alert v-if="errorMessage" type="error" :show-icon="true">
      {{ t('logs.loadFailed') }}: {{ errorMessage }}
    </n-alert>

    <n-alert type="info" :show-icon="true" :bordered="true">
      <template #icon><CircleAlert :size="16" :stroke-width="2" /></template>
      {{ t('logs.retentionNote', { days: retentionDays }) }}
    </n-alert>

    <div class="toolbar">
      <n-space :size="8" align="center">
        <n-select
          v-model:value="filters.result"
          :options="resultOptions"
          size="small"
          style="width: 160px"
          @update:value="applyFilters"
        />
        <n-input
          v-model:value="filters.player"
          size="small"
          style="width: 150px"
          :placeholder="t('logs.filterPlayer')"
          clearable
          @keyup.enter="applyFilters"
        />
        <n-input
          v-model:value="filters.host"
          size="small"
          style="width: 190px"
          :placeholder="t('logs.filterHost')"
          clearable
          @keyup.enter="applyFilters"
        />
        <n-button size="small" @click="applyFilters">{{ t('common.search') }}</n-button>
        <n-button size="small" quaternary @click="resetFilters">{{ t('logs.reset') }}</n-button>
      </n-space>

      <n-space :size="8" align="center">
        <span class="faint" style="font-size: 11.5px">{{ t('logs.total', { n: total }) }}</span>
        <n-button size="small" :loading="loading" @click="load">
          <template #icon><RefreshCw :size="14" :stroke-width="2" /></template>
        </n-button>
      </n-space>
    </div>

    <div class="card">
      <table class="grid">
        <thead>
          <tr>
            <th>{{ t('logs.colTime') }}</th>
            <th>{{ t('logs.colClient') }}</th>
            <th>{{ t('logs.colHost') }}</th>
            <th>{{ t('logs.colRoute') }}</th>
            <th>{{ t('logs.colPlayer') }}</th>
            <th class="num">{{ t('logs.colDuration') }}</th>
            <th class="num">{{ t('logs.colUp') }}</th>
            <th class="num">{{ t('logs.colDown') }}</th>
            <th>{{ t('logs.colResult') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="entry in logs" :key="entry.id">
            <td class="mono faint" style="font-size: 11.5px">{{ formatTime(entry.ended_at) }}</td>
            <td class="mono">{{ entry.client_ip }}</td>
            <td class="mono">
              {{ entry.host || '—' }}
              <!-- The literal address is shown only when it differs from the
                   normalised one, which is where a modded client's extra tokens
                   become visible. -->
              <div v-if="entry.raw_host && entry.raw_host !== entry.host" class="faint" style="font-size: 11px">
                {{ entry.raw_host }}
              </div>
            </td>
            <td class="mono muted">
              {{ entry.route || '—' }}
              <div v-if="entry.instance" class="faint" style="font-size: 11px">
                {{ entry.instance }}
              </div>
            </td>
            <td>
              <b v-if="entry.player">{{ entry.player }}</b>
              <span v-else class="faint">{{ intentLabel(entry.intent) }}</span>
            </td>
            <td class="num mono">{{ formatDuration(entry.duration_ms) }}</td>
            <td class="num mono">{{ formatBytes(entry.bytes_up) }}</td>
            <td class="num mono">{{ formatBytes(entry.bytes_down) }}</td>
            <td>
              <n-tag size="tiny" :bordered="false" :type="resultType(entry.result)">
                {{ resultLabel(entry.result) }}
              </n-tag>
              <div v-if="entry.error" class="faint" style="font-size: 11px">{{ entry.error }}</div>
            </td>
          </tr>
          <tr v-if="!logs.length">
            <td colspan="9" class="muted">{{ t('logs.empty') }}</td>
          </tr>
        </tbody>
      </table>
    </div>

    <div class="pager">
      <n-button size="small" :disabled="!canGoBack" @click="step(-1)">{{ t('logs.prev') }}</n-button>
      <span class="faint" style="font-size: 11.5px">
        {{ t('logs.page', { page }) }} / {{ lastPage }}
      </span>
      <n-button size="small" :disabled="!canGoForward" @click="step(1)">{{ t('logs.next') }}</n-button>
    </div>
  </n-space>
</template>

<style scoped>
.toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.pager {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 12px;
}
</style>
