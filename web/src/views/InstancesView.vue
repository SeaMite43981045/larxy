<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { NAlert, NCheckbox, NInput, NRadio, NResult, NSpace, NTag } from 'naive-ui'
import { CircleAlert, Plus, Search } from '@lucide/vue'

import {
  fetchInstance,
  fetchInstances,
  type InstanceView,
  type LiveSession,
} from '../api/client'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()

/** Where the last-viewed instance is remembered. See docs/UI.md. */
const STORAGE_KEY = 'larxy.selectedInstance'

const instances = ref<InstanceView[]>([])
const players = ref<LiveSession[]>([])
const search = ref('')
const loading = ref(false)
const errorMessage = ref('')

const requestedName = computed(() =>
  typeof route.params.name === 'string' ? route.params.name : '',
)

/**
 * The selected instance, or null.
 *
 * A name in the URL that no longer exists resolves to null rather than to a
 * phantom instance: a backend can be removed between visits, and the honest
 * answer is the empty state. That is the edge case "remember my last choice"
 * usually ships without.
 */
const selected = computed(
  () => instances.value.find((item) => item.name === requestedName.value) ?? null,
)

const filtered = computed(() => {
  const needle = search.value.trim().toLowerCase()
  if (!needle) return instances.value
  return instances.value.filter(
    (item) =>
      item.name.toLowerCase().includes(needle) || item.address.toLowerCase().includes(needle),
  )
})

async function loadList(): Promise<void> {
  loading.value = true
  try {
    instances.value = await fetchInstances()
    errorMessage.value = ''
  } catch (error) {
    errorMessage.value = error instanceof Error ? error.message : String(error)
  } finally {
    loading.value = false
  }
}

async function loadDetail(name: string): Promise<void> {
  if (!name) {
    players.value = []
    return
  }
  try {
    const res = await fetchInstance(name)
    players.value = res.players ?? []
  } catch {
    // The detail is supplementary; the empty state and the list still stand.
    players.value = []
  }
}

async function select(name: string): Promise<void> {
  localStorage.setItem(STORAGE_KEY, name)
  await router.replace({ name: 'instances', params: { name } })
}

onMounted(async () => {
  await loadList()

  // Nothing named in the URL: restore the remembered instance, but only if it
  // still exists. Otherwise the empty state is shown, which is what a first visit
  // gets as well.
  if (!requestedName.value) {
    const remembered = localStorage.getItem(STORAGE_KEY)
    if (remembered && instances.value.some((item) => item.name === remembered)) {
      await router.replace({ name: 'instances', params: { name: remembered } })
      return
    }
  }
  await loadDetail(requestedName.value)
})

watch(requestedName, (name) => {
  void loadDetail(name)
})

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

function formatDuration(seconds: number): string {
  const total = Math.max(0, Math.floor(seconds))
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(h)}:${pad(m)}:${pad(s)}`
}

function healthClass(instance: InstanceView): string {
  if (!instance.health.known) return 'pill warn'
  return instance.health.healthy ? 'pill ok' : 'pill bad'
}

function forwardingHint(mode: string): string {
  if (mode === 'proxy_v2') return t('instances.forwardingHintProxyV2')
  if (mode === 'bungee_legacy') return t('instances.forwardingHintBungee')
  return t('instances.forwardingHintNone')
}
</script>

<template>
  <n-space vertical :size="16">
    <n-alert v-if="errorMessage" type="error" :show-icon="true">
      {{ t('instances.loadFailed') }}: {{ errorMessage }}
    </n-alert>

    <n-alert type="info" :show-icon="true" :bordered="true">
      <template #icon><CircleAlert :size="16" :stroke-width="2" /></template>
      {{ t('instances.readOnlyNote') }}
    </n-alert>

    <div class="master-detail">
      <aside class="master">
        <div class="master-hd">
          <n-input v-model:value="search" size="small" clearable :placeholder="t('instances.searchPlaceholder')">
            <template #prefix><Search :size="14" :stroke-width="2" /></template>
          </n-input>
        </div>

        <ul class="inst-list">
          <li
            v-for="item in filtered"
            :key="item.name"
            :class="{ on: item.name === selected?.name }"
            @click="select(item.name)"
          >
            <div class="inst-row">
              <span :class="healthClass(item)"><span class="dot" /></span>
              <div class="txt">
                <div class="inst-name">{{ item.name }}</div>
                <div class="inst-addr mono faint">{{ item.address }}</div>
              </div>
              <span class="inst-players">{{ item.players }}</span>
            </div>
          </li>
          <li v-if="!filtered.length" class="empty muted">
            {{ t('dashboard.noInstances') }}
          </li>
        </ul>

        <div class="master-ft">
          <button class="ghost-btn" disabled>
            <Plus :size="14" :stroke-width="2" />
            {{ t('instances.newInstance') }}
          </button>
        </div>
      </aside>

      <div v-if="selected" class="detail">
        <div class="detail-hd">
          <div>
            <h2>
              {{ selected.name }}
              <span :class="healthClass(selected)">
                <span class="dot" />
                {{
                  !selected.health.known
                    ? t('instances.healthUnknown')
                    : selected.health.healthy
                      ? t('instances.healthKnown')
                      : t('instances.healthDown')
                }}
              </span>
            </h2>
            <div class="faint mono" style="font-size: 11.5px">
              {{ selected.address }}
              <template v-if="selected.health.known && selected.health.healthy">
                · {{ selected.health.latency_ms ?? 0 }} ms
              </template>
              · {{ t('instances.usedByRoutes', { n: selected.routes.length }) }}
            </div>
            <div v-if="selected.health.known && !selected.health.healthy" class="faint" style="font-size: 11.5px">
              {{ selected.health.error }}
            </div>
          </div>
          <div class="row-actions">
            <n-checkbox :checked="selected.enabled" disabled>{{ t('instances.enabled') }}</n-checkbox>
          </div>
        </div>

        <section class="block">
          <h3>{{ t('instances.players') }}<span class="faint">{{ players.length }}</span></h3>
          <div class="card">
            <table class="grid">
              <thead>
                <tr>
                  <th>{{ t('instances.colPlayer') }}</th>
                  <th>{{ t('instances.colClientIp') }}</th>
                  <th>{{ t('instances.colProtocol') }}</th>
                  <th class="num">{{ t('instances.colDuration') }}</th>
                  <th class="num">{{ t('instances.colUp') }}</th>
                  <th class="num">{{ t('instances.colDown') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="session in players" :key="session.id">
                  <td><b>{{ session.player_name || t('common.unknown') }}</b></td>
                  <td class="mono muted">{{ session.client_addr }}</td>
                  <td class="mono faint">{{ session.protocol }}</td>
                  <td class="num mono">{{ formatDuration(session.duration_seconds) }}</td>
                  <td class="num mono">{{ formatBytes(session.bytes_up) }}</td>
                  <td class="num mono">{{ formatBytes(session.bytes_down) }}</td>
                </tr>
                <tr v-if="!players.length">
                  <td colspan="6" class="muted">{{ t('instances.playersEmpty') }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </section>

        <section class="block">
          <h3>{{ t('instances.connectionParams') }}</h3>
          <div class="field-grid">
            <label>
              {{ t('instances.displayName') }}
              <n-input :value="selected.name" size="small" disabled />
            </label>
            <label>
              {{ t('instances.address') }}
              <n-input :value="selected.address" size="small" disabled class="mono" />
            </label>
            <label>
              {{ t('instances.weight') }}
              <n-input :value="String(selected.weight)" size="small" disabled />
            </label>
            <label class="inline">
              <n-checkbox :checked="selected.enabled" disabled>
                {{ t('instances.joinLoadBalancing') }}
              </n-checkbox>
            </label>
          </div>
        </section>

        <section class="block">
          <h3>{{ t('instances.forwarding') }}</h3>
          <div class="radios">
            <label :class="{ on: selected.forwarding === 'none' }">
              <n-radio :checked="selected.forwarding === 'none'" disabled :value="'none'" />
              <span class="txt">
                {{ t('instances.forwardingNone') }}
                <span class="faint">{{ t('instances.forwardingNoneHint') }}</span>
              </span>
            </label>
            <label :class="{ on: selected.forwarding === 'proxy_v2' }">
              <n-radio :checked="selected.forwarding === 'proxy_v2'" disabled :value="'proxy_v2'" />
              <span class="txt">
                {{ t('instances.forwardingProxyV2') }}
                <span class="faint">{{ t('instances.forwardingProxyV2Hint') }}</span>
              </span>
            </label>
            <label :class="{ on: selected.forwarding === 'bungee_legacy' }">
              <n-radio :checked="selected.forwarding === 'bungee_legacy'" disabled :value="'bungee_legacy'" />
              <span class="txt">
                {{ t('instances.forwardingBungee') }}
                <span class="faint">{{ t('instances.forwardingBungeeHint') }}</span>
              </span>
            </label>
          </div>
          <div class="hint">
            <CircleAlert :size="15" :stroke-width="2" />
            <div>{{ forwardingHint(selected.forwarding) }}</div>
          </div>
        </section>

        <section class="block">
          <h3>{{ t('instances.motdMaintenance') }}</h3>
          <div class="field-grid">
            <label class="inline">
              <n-checkbox :checked="selected.maintenance" disabled>
                {{ t('instances.maintenanceMode') }}
              </n-checkbox>
            </label>
            <label>
              {{ t('instances.maintenanceMOTD') }}
              <n-input :value="selected.maintenance_motd" size="small" disabled />
            </label>
            <label>
              {{ t('instances.motdOverride') }}
              <n-input
                :value="selected.motd_override"
                size="small"
                disabled
                :placeholder="t('instances.motdOverridePlaceholder')"
              />
            </label>
          </div>
        </section>

        <section class="block">
          <h3>{{ t('instances.backendVersion') }}</h3>
          <n-space :size="8" align="center">
            <n-tag size="small" :bordered="false">
              {{ selected.health.backend_version || t('common.unknown') }}
            </n-tag>
            <n-tag v-if="selected.health.backend_protocol" size="small" :bordered="false">
              protocol {{ selected.health.backend_protocol }}
            </n-tag>
            <span class="faint" style="font-size: 11.5px">
              {{ selected.health.backend_motd }}
            </span>
          </n-space>
        </section>
      </div>

      <!-- Nothing selected: a first visit, or a remembered instance that has since
           been removed. status="info", not 404 or error — nothing went wrong. -->
      <n-result
        v-else
        status="info"
        size="large"
        :title="t('instances.emptyTitle')"
        :description="t('instances.emptyBody')"
      />
    </div>
  </n-space>
</template>

<style scoped>
.master-detail {
  display: grid;
  grid-template-columns: 286px minmax(0, 1fr);
  gap: 16px;
  align-items: start;
}

.master {
  border: 1px solid var(--border);
  border-radius: 2px;
  background: var(--panel);
  overflow: hidden;
}

.master-hd {
  padding: 10px;
  border-bottom: 1px solid var(--border);
}

.master-ft {
  padding: 10px;
  border-top: 1px solid var(--border);
}

.inst-list {
  list-style: none;
  margin: 0;
  padding: 0;
}

.inst-list li {
  border-bottom: 1px solid var(--border);
  cursor: pointer;
}

.inst-list li:last-child {
  border-bottom: 0;
}

.inst-list li:hover {
  background: var(--row-hover);
}

.inst-list li.on {
  background: var(--accent-soft);
  box-shadow: inset 2px 0 0 var(--accent);
}

.inst-list li.empty {
  cursor: default;
  padding: 14px;
  font-size: 12.5px;
}

.inst-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 12px;
}

.inst-row .txt {
  min-width: 0;
}

.inst-name {
  font-size: 12.5px;
  font-weight: 550;
}

.inst-addr {
  font-size: 11px;
}

.inst-players {
  margin-left: auto;
  font-variant-numeric: tabular-nums;
  font-size: 12.5px;
  color: var(--text-2);
}

.ghost-btn {
  width: 100%;
  height: 26px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  border: 1px solid transparent;
  border-radius: 2px;
  background: transparent;
  color: var(--text-3);
  font: inherit;
  font-size: 11.5px;
  cursor: not-allowed;
}

.detail {
  display: flex;
  flex-direction: column;
  gap: 20px;
  min-width: 0;
}

.detail-hd {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  padding-bottom: 12px;
  border-bottom: 1px solid var(--border);
}

.detail-hd h2 {
  margin: 0 0 5px;
  font-size: 15px;
  font-weight: 600;
  display: flex;
  align-items: center;
  gap: 9px;
}

.row-actions {
  flex: 0 0 auto;
}

.block h3 {
  margin: 0 0 10px;
  font-size: 11px;
  font-weight: 600;
  color: var(--text-3);
  text-transform: uppercase;
  letter-spacing: 0.06em;
  display: flex;
  align-items: center;
  gap: 8px;
}

.block h3 .faint {
  font-weight: 400;
  text-transform: none;
  letter-spacing: 0;
}

.field-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(230px, 1fr));
  gap: 12px 16px;
}

.field-grid label {
  display: flex;
  flex-direction: column;
  gap: 5px;
  font-size: 11.5px;
  color: var(--text-2);
}

.field-grid label.inline {
  flex-direction: row;
  align-items: center;
  gap: 8px;
  font-size: 12.5px;
  color: var(--text);
  align-self: end;
}

.radios {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--border);
  border-radius: 2px;
  overflow: hidden;
}

.radios label {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 11px 13px;
  font-size: 12.5px;
  border-bottom: 1px solid var(--border);
}

.radios label:last-child {
  border-bottom: 0;
}

.radios label.on {
  background: var(--accent-soft);
}

.radios .txt {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.radios .faint {
  font-size: 11.5px;
}

.hint {
  display: flex;
  gap: 9px;
  margin-top: 12px;
  padding: 11px 13px;
  font-size: 12px;
  line-height: 1.7;
  border: 1px solid var(--border);
  border-left: 2px solid var(--accent);
  border-radius: 2px;
  background: var(--accent-soft);
}

.hint :deep(svg) {
  flex: 0 0 auto;
  margin-top: 2px;
  color: var(--accent-text);
}

@media (max-width: 1100px) {
  .master-detail {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
