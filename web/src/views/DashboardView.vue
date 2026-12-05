<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import TrafficChart from '../components/TrafficChart.vue'
import { NAlert, NButton, NSpace } from 'naive-ui'
import { CircleAlert, CircleCheck, RefreshCw } from '@lucide/vue'

import {
  fetchDiagnostics,
  fetchInstances,
  fetchOverview,
  fetchRoutes,
  type Finding,
  type InstanceView,
  type Overview,
  type RouteView,
} from '../api/client'

const { t } = useI18n()

const overview = ref<Overview | null>(null)
const instances = ref<InstanceView[]>([])
const routes = ref<RouteView[]>([])
const loading = ref(false)
const errorMessage = ref('')
// The self-check results. They are the dashboard's own honesty: several ways of
// being misconfigured produce a dashboard that looks perfectly well.
const findings = ref<Finding[]>([])

let timer: number | undefined

async function load(): Promise<void> {
  loading.value = true
  try {
    const [o, i, r, d] = await Promise.all([
      fetchOverview(),
      fetchInstances(),
      fetchRoutes(),
      fetchDiagnostics(),
    ])
    overview.value = o
    instances.value = i
    routes.value = r
    findings.value = d.findings
    errorMessage.value = ''
  } catch (error) {
    errorMessage.value = error instanceof Error ? error.message : String(error)
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  void load()
  // Live figures are cheap to read, so the dashboard refreshes on its own. A
  // push channel is M4; polling is honest about what it is.
  timer = window.setInterval(() => void load(), 5000)
})

onBeforeUnmount(() => {
  if (timer !== undefined) window.clearInterval(timer)
})

/** Naive-ui's alert types, which are close enough to the severities to map. */
function findingType(severity: Finding['severity']): 'error' | 'warning' | 'info' {
  return severity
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

function formatUptime(seconds: number): string {
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  const parts: string[] = []
  if (days) parts.push(`${days}d`)
  if (hours) parts.push(`${hours}h`)
  if (minutes) parts.push(`${minutes}m`)
  if (!parts.length) parts.push(`${seconds}s`)
  return parts.join(' ')
}

function healthClass(instance: InstanceView): string {
  if (!instance.health.known) return 'pill warn'
  return instance.health.healthy ? 'pill ok' : 'pill bad'
}

function healthLabel(instance: InstanceView): string {
  if (!instance.health.known) return t('instances.healthUnknown')
  if (instance.health.healthy) {
    return `${t('instances.healthKnown')} · ${instance.health.latency_ms ?? 0} ms`
  }
  return t('instances.healthDown')
}
</script>

<template>
  <n-space vertical :size="18">
    <n-alert v-if="errorMessage" type="error" :show-icon="true">
      {{ t('dashboard.loadFailed') }}: {{ errorMessage }}
    </n-alert>

    <section class="stats">
      <div class="stat">
        <div class="k">{{ t('dashboard.onlinePlayers') }}</div>
        <div class="v">{{ overview?.players ?? 0 }}</div>
        <div class="sub faint">
          {{ t('dashboard.instancesHint', { n: overview?.instances ?? 0 }) }}
        </div>
      </div>
      <div class="stat">
        <div class="k">{{ t('dashboard.activeConnections') }}</div>
        <div class="v">{{ overview?.connections ?? 0 }}</div>
        <div class="sub faint">
          {{ t('dashboard.routesHint', { n: overview?.routes ?? 0 }) }}
        </div>
      </div>
      <div class="stat">
        <div class="k">{{ t('dashboard.bytesDown') }}</div>
        <div class="v">{{ formatBytes(overview?.bytes_down ?? 0) }}</div>
        <div class="sub faint">{{ t('dashboard.crumb') }}</div>
      </div>
      <div class="stat">
        <div class="k">{{ t('dashboard.bytesOut') }}</div>
        <div class="v">{{ formatBytes(overview?.bytes_up ?? 0) }}</div>
        <div class="sub faint">
          {{ t('dashboard.healthSummary', {
            healthy: overview?.instances_healthy ?? 0,
            known: overview?.instances_known ?? 0,
          }) }}
        </div>
      </div>
    </section>

    <div class="toolbar">
      <span class="faint mono" style="font-size: 11px">
        {{ overview?.version }} · up {{ formatUptime(overview?.uptime_seconds ?? 0) }}
        <template v-if="overview?.listeners?.length"> · {{ overview.listeners.join(', ') }}</template>
      </span>
      <n-button size="small" :loading="loading" @click="load">
        <template #icon><RefreshCw :size="14" :stroke-width="2" /></template>
        {{ t('common.refresh') }}
      </n-button>
    </div>

    <TrafficChart />

    <div class="grid2">
      <div class="card">
        <header>
          <b>{{ t('dashboard.instancesTitle') }}</b>
          <span class="pill">
            <component :is="CircleCheck" :size="13" :stroke-width="2" />
            {{ t('dashboard.healthSummary', {
              healthy: overview?.instances_healthy ?? 0,
              known: overview?.instances_known ?? 0,
            }) }}
          </span>
        </header>
        <table class="grid">
          <thead>
            <tr>
              <th>{{ t('instances.displayName') }}</th>
              <th>{{ t('instances.latency') }}</th>
              <th class="num">{{ t('instances.colPlayer') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="instance in instances" :key="instance.name">
              <td>
                {{ instance.name }}
                <div class="faint mono" style="font-size: 11px">{{ instance.address }}</div>
              </td>
              <td>
                <span :class="healthClass(instance)">
                  <span class="dot" />
                  {{ healthLabel(instance) }}
                </span>
              </td>
              <td class="num">{{ instance.players }}</td>
            </tr>
            <tr v-if="!instances.length">
              <td colspan="3" class="muted">{{ t('dashboard.noInstances') }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <div class="card">
        <header><b>{{ t('dashboard.routesTitle') }}</b></header>
        <table class="grid">
          <thead>
            <tr>
              <th>{{ t('routes.colHosts') }}</th>
              <th>{{ t('routes.colInstances') }}</th>
              <th class="num">{{ t('routes.colPlayers') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="item in routes" :key="item.name">
              <td class="mono">{{ item.hosts.concat(item.wildcards).join(', ') }}</td>
              <td class="mono muted">{{ item.instances.join(', ') }}</td>
              <td class="num">{{ item.players }}</td>
            </tr>
            <tr v-if="!routes.length">
              <td colspan="3" class="muted">{{ t('dashboard.noRoutes') }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <!--
      The configuration self-check. It sits here rather than on a page of its own
      because these are the things that make the rest of this screen misleading: a
      route with no usable instance, a backend that cannot speak its forwarding
      mode, a listener nothing outside this machine can reach.
    -->
    <n-alert
      v-for="finding in findings"
      :key="finding.code + finding.route + finding.instance"
      :type="findingType(finding.severity)"
      :show-icon="true"
      :bordered="true"
    >
      <template #icon><CircleAlert :size="16" :stroke-width="2" /></template>
      <div>{{ finding.message }}</div>
      <div v-if="finding.advice" class="faint" style="font-size: 11.5px; margin-top: 4px">
        {{ finding.advice }}
      </div>
    </n-alert>
  </n-space>
</template>

<style scoped>
.stats {
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  border-top: 1px solid var(--border);
  border-bottom: 1px solid var(--border);
}

.stat {
  padding: 15px 20px 15px 0;
}

.stat + .stat {
  border-left: 1px solid var(--border);
  padding-left: 20px;
}

.stat .k {
  font-size: 11px;
  color: var(--text-3);
  text-transform: uppercase;
  letter-spacing: 0.06em;
}

.stat .v {
  margin-top: 5px;
  font-size: 25px;
  font-weight: 600;
  letter-spacing: -0.02em;
  font-variant-numeric: tabular-nums;
}

.stat .sub {
  margin-top: 5px;
  font-size: 11px;
}

.toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.grid2 {
  display: grid;
  grid-template-columns: 1.2fr 1fr;
  gap: 16px;
}

@media (max-width: 1100px) {
  .stats {
    grid-template-columns: repeat(2, 1fr);
  }
  .stat:nth-child(3) {
    border-left: 0;
    padding-left: 0;
  }
  .grid2 {
    grid-template-columns: 1fr;
  }
}
</style>
