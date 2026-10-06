<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  NAlert,
  NButton,
  NCheckbox,
  NInput,
  NInputNumber,
  NModal,
  NPopconfirm,
  NRadio,
  NSpace,
  NTag,
  useMessage,
} from 'naive-ui'
import { CircleAlert, Info, Plus, RefreshCw, Search, Trash2 } from '@lucide/vue'

import {
  createInstance,
  deleteInstance,
  fetchInstance,
  fetchInstances,
  updateInstance,
  type InstanceView,
  type LiveSession,
} from '../api/client'
import { useAuthStore } from '../stores/auth'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const message = useMessage()

/** Where the last-viewed instance is remembered. See docs/UI.md. */
const STORAGE_KEY = 'larxy.selectedInstance'

const FORWARDING_MODES = ['none', 'proxy_v2', 'bungee_legacy'] as const

// bungee_legacy is not implemented, and the server refuses to store it. Offering
// it as a live option would contradict that and, because the hint tells the
// operator to reconfigure the backend, could leave a backend refusing every
// connection. It stays visible so the reason is readable, but it cannot be
// selected.
const UNAVAILABLE_MODES = new Set<string>(['bungee_legacy'])

const instances = ref<InstanceView[]>([])
const players = ref<LiveSession[]>([])
const search = ref('')
const loading = ref(false)
const saving = ref(false)
const errorMessage = ref('')

const canWrite = computed(() => auth.can('instances.write'))
// Only an unrestricted writer may create: a scoped one would not be able to
// manage what it had just made.
const canCreate = computed(() => canWrite.value && (auth.user?.all_instances ?? false))

const requestedName = computed(() =>
  typeof route.params.name === 'string' ? route.params.name : '',
)

/**
 * The selected instance, or null.
 *
 * A name in the URL that no longer exists resolves to null rather than to a
 * phantom instance: a backend can be removed between visits, and the honest
 * answer is the empty state.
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

/**
 * The editable copy of the selected instance.
 *
 * Edits are held here rather than written straight through, so a half-typed
 * address is not sent, and "there are unsaved changes" is a question the UI can
 * actually answer.
 */
const draft = reactive({
  address: '',
  weight: 1,
  enabled: true,
  maintenance: false,
  maintenanceMOTD: '',
  motdOverride: '',
  forwarding: 'none',
})

function resetDraft(instance: InstanceView | null): void {
  if (!instance) return
  draft.address = instance.address
  draft.weight = instance.weight
  draft.enabled = instance.enabled
  draft.maintenance = instance.maintenance
  draft.maintenanceMOTD = instance.maintenance_motd
  draft.motdOverride = instance.motd_override
  draft.forwarding = instance.forwarding
}

const dirty = computed(() => {
  const instance = selected.value
  if (!instance) return false
  return (
    draft.address !== instance.address ||
    draft.weight !== instance.weight ||
    draft.enabled !== instance.enabled ||
    draft.maintenance !== instance.maintenance ||
    draft.maintenanceMOTD !== instance.maintenance_motd ||
    draft.motdOverride !== instance.motd_override ||
    draft.forwarding !== instance.forwarding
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
    // The detail is supplementary; the list and the empty state still stand.
    players.value = []
  }
}

async function select(name: string): Promise<void> {
  localStorage.setItem(STORAGE_KEY, name)
  await router.replace({ name: 'instances', params: { name } })
}

onMounted(async () => {
  await loadList()

  if (!requestedName.value) {
    const remembered = localStorage.getItem(STORAGE_KEY)
    if (remembered && instances.value.some((item) => item.name === remembered)) {
      await router.replace({ name: 'instances', params: { name: remembered } })
      return
    }
  }
  await loadDetail(requestedName.value)
})

watch(requestedName, async (name) => {
  resetDraft(instances.value.find((item) => item.name === name) ?? null)
  await loadDetail(name)
})

// A refresh replaces the list, so the draft is re-seeded from whatever the server
// now reports rather than being left to drift.
watch(instances, (list) => {
  resetDraft(list.find((item) => item.name === requestedName.value) ?? null)
})

async function save(): Promise<void> {
  const instance = selected.value
  if (!instance) return

  saving.value = true
  try {
    const res = await updateInstance(instance.name, {
      address: draft.address,
      weight: draft.weight,
      enabled: draft.enabled,
      maintenance: draft.maintenance,
      maintenance_motd: draft.maintenanceMOTD,
      motd_override: draft.motdOverride,
      forwarding: draft.forwarding,
    })
    instances.value = res.instances
    message.success(t('instances.saved'))
  } catch (error) {
    message.error(error instanceof Error ? error.message : String(error))
  } finally {
    saving.value = false
  }
}

async function remove(instance: InstanceView): Promise<void> {
  try {
    const res = await deleteInstance(instance.name)
    instances.value = res.instances
    message.success(t('instances.deleted'))
    if (instance.name === requestedName.value) {
      localStorage.removeItem(STORAGE_KEY)
      await router.replace({ name: 'instances', params: {} })
    }
  } catch (error) {
    // The common failure is a route still pointing here; the server says which.
    message.error(error instanceof Error ? error.message : String(error))
  }
}

// ---- create -----------------------------------------------------------------

const createDialog = ref(false)
const newInstance = reactive({
  name: '',
  address: '',
  weight: 1,
  forwarding: 'none',
})

function openCreate(): void {
  Object.assign(newInstance, { name: '', address: '', weight: 1, forwarding: 'none' })
  createDialog.value = true
}

async function submitCreate(): Promise<void> {
  try {
    const res = await createInstance({ ...newInstance })
    instances.value = res.instances
    createDialog.value = false
    message.success(t('instances.created'))
    await select(newInstance.name)
  } catch (error) {
    message.error(error instanceof Error ? error.message : String(error))
  }
}

// ---- helpers ----------------------------------------------------------------

function forwardBytes(bytes: number): string {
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
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(Math.floor(total / 3600))}:${pad(Math.floor((total % 3600) / 60))}:${pad(total % 60)}`
}

function healthClass(instance: InstanceView): string {
  if (!instance.health.known) return 'pill warn'
  return instance.health.healthy ? 'pill ok' : 'pill bad'
}

function healthLabel(instance: InstanceView): string {
  if (!instance.health.known) return t('instances.healthUnknown')
  if (instance.health.healthy) return t('instances.healthKnown')
  return t('instances.healthDown')
}

function forwardingHint(mode: string): string {
  if (mode === 'proxy_v2') return t('instances.forwardingHintProxyV2')
  if (mode === 'bungee_legacy') return t('instances.forwardingHintBungee')
  return t('instances.forwardingHintNone')
}

function forwardingLabel(mode: string): string {
  if (mode === 'proxy_v2') return t('instances.forwardingProxyV2')
  if (mode === 'bungee_legacy') return t('instances.forwardingBungee')
  return t('instances.forwardingNone')
}

function forwardingNote(mode: string): string {
  if (mode === 'proxy_v2') return t('instances.forwardingProxyV2Hint')
  if (mode === 'bungee_legacy') return t('instances.forwardingBungeeHint')
  return t('instances.forwardingNoneHint')
}
</script>

<template>
  <n-space vertical :size="16">
    <n-alert v-if="errorMessage" type="error" :show-icon="true">
      {{ t('instances.loadFailed') }}: {{ errorMessage }}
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
          <n-button v-if="canCreate" size="tiny" quaternary block @click="openCreate">
            <template #icon><Plus :size="13" :stroke-width="2" /></template>
            {{ t('instances.newInstance') }}
          </n-button>
          <n-button v-else size="tiny" quaternary block disabled>
            <template #icon><Plus :size="13" :stroke-width="2" /></template>
            {{ t('instances.newInstance') }}
          </n-button>
        </div>
      </aside>

      <div v-if="selected" class="detail">
        <div class="detail-hd">
          <div>
            <h2>
              {{ selected.name }}
              <span :class="healthClass(selected)">
                <span class="dot" />
                {{ healthLabel(selected) }}
              </span>
            </h2>
            <div class="faint mono" style="font-size: 11.5px">
              {{ selected.address }}
              <template v-if="selected.health.known && selected.health.healthy">
                · {{ selected.health.latency_ms ?? 0 }} ms
              </template>
              · {{ t('instances.usedByRoutes', { n: selected.routes.length }) }}
            </div>
            <div
              v-if="selected.health.known && !selected.health.healthy"
              class="faint"
              style="font-size: 11.5px"
            >
              {{ selected.health.error }}
            </div>
          </div>

          <n-space v-if="canWrite" :size="8" align="center">
            <n-button size="small" :loading="loading" @click="loadList">
              <template #icon><RefreshCw :size="14" :stroke-width="2" /></template>
            </n-button>
            <n-button size="small" type="primary" :disabled="!dirty" :loading="saving" @click="save">
              {{ t('users.save') }}
            </n-button>
            <n-popconfirm @positive-click="remove(selected)">
              <template #trigger>
                <n-button size="small" quaternary type="error">
                  <template #icon><Trash2 :size="14" :stroke-width="2" /></template>
                </n-button>
              </template>
              <div><b>{{ t('instances.confirmDeleteTitle') }}</b></div>
              <div>{{ t('instances.confirmDeleteBody') }}</div>
            </n-popconfirm>
          </n-space>
          <n-button v-else size="small" :loading="loading" @click="loadList">
            <template #icon><RefreshCw :size="14" :stroke-width="2" /></template>
          </n-button>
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
                  <td class="num mono">{{ forwardBytes(session.bytes_up) }}</td>
                  <td class="num mono">{{ forwardBytes(session.bytes_down) }}</td>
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
              <n-input v-model:value="draft.address" size="small" :disabled="!canWrite" class="mono" />
            </label>
            <label>
              {{ t('instances.weight') }}
              <n-input-number v-model:value="draft.weight" size="small" :min="0" :disabled="!canWrite" />
            </label>
            <label class="inline">
              <n-checkbox v-model:checked="draft.enabled" :disabled="!canWrite">
                {{ t('instances.enabled') }}
              </n-checkbox>
            </label>
          </div>
        </section>

        <section class="block">
          <h3>{{ t('instances.forwarding') }}</h3>
          <div class="radios">
            <label
              v-for="mode in FORWARDING_MODES"
              :key="mode"
              :class="{ on: draft.forwarding === mode }"
              @click="canWrite && !UNAVAILABLE_MODES.has(mode) && (draft.forwarding = mode)"
            >
              <n-radio
                :checked="draft.forwarding === mode"
                :disabled="!canWrite || UNAVAILABLE_MODES.has(mode)"
                :value="mode"
              />
              <span class="txt">
                {{ forwardingLabel(mode) }}
                <span class="faint">{{ forwardingNote(mode) }}</span>
                <span v-if="UNAVAILABLE_MODES.has(mode)" class="unavailable">
                  {{ t('instances.forwardingUnavailable') }}
                </span>
              </span>
            </label>
          </div>
          <div class="hint">
            <CircleAlert :size="15" :stroke-width="2" />
            <div>{{ forwardingHint(draft.forwarding) }}</div>
          </div>
        </section>

        <section class="block">
          <h3>{{ t('instances.motdMaintenance') }}</h3>
          <div class="field-grid">
            <label class="inline">
              <n-checkbox v-model:checked="draft.maintenance" :disabled="!canWrite">
                {{ t('instances.maintenanceMode') }}
              </n-checkbox>
            </label>
            <label>
              {{ t('instances.maintenanceMOTD') }}
              <n-input v-model:value="draft.maintenanceMOTD" size="small" :disabled="!canWrite" />
            </label>
            <label>
              {{ t('instances.motdOverride') }}
              <n-input
                v-model:value="draft.motdOverride"
                size="small"
                :disabled="!canWrite"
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
           been removed. Hand-built rather than <n-result>, because the mockup
           calls for a bordered panel with a fixed minimum height — that height is
           what keeps the two-column layout from collapsing when nothing is
           selected, and n-result provides neither. Not an error state: nothing
           has gone wrong, the user simply has not picked anything. -->
      <div v-else class="result">
        <div class="r-icon">
          <Info :size="56" :stroke-width="1.25" />
        </div>
        <h4 class="r-title">{{ t('instances.emptyTitle') }}</h4>
        <p class="r-desc">{{ t('instances.emptyBody') }}</p>
      </div>
    </div>

    <n-modal v-model:show="createDialog">
      <div class="dialog">
        <header><b>{{ t('instances.newInstance') }}</b></header>
        <div class="body">
          <n-space vertical :size="12">
            <label class="field">
              {{ t('instances.displayName') }}
              <n-input v-model:value="newInstance.name" size="small" class="mono" />
            </label>
            <label class="field">
              {{ t('instances.address') }}
              <n-input
                v-model:value="newInstance.address"
                size="small"
                class="mono"
                placeholder="127.0.0.1:25566"
              />
            </label>
            <label class="field">
              {{ t('instances.forwarding') }}
              <n-radio
                v-for="mode in FORWARDING_MODES"
                :key="mode"
                :checked="newInstance.forwarding === mode"
                :value="mode"
                @change="newInstance.forwarding = mode"
              >
                {{ forwardingLabel(mode) }}
              </n-radio>
            </label>
          </n-space>
        </div>
        <footer>
          <n-space justify="end" :size="8">
            <n-button size="small" @click="createDialog = false">{{ t('users.cancel') }}</n-button>
            <n-button size="small" type="primary" @click="submitCreate">{{ t('users.save') }}</n-button>
          </n-space>
        </footer>
      </div>
    </n-modal>
  </n-space>
</template>

<style scoped>
/* The mockup's empty state: a bordered panel with a fixed minimum height, so the
   two-column layout keeps its shape whether or not an instance is selected. */
.result {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  text-align: center;
  min-height: 440px;
  padding: 56px 24px;
  border: 1px solid var(--border);
  border-radius: 2px;
  background: var(--panel);
}

.result .r-icon {
  color: var(--text-3);
  margin-bottom: 18px;
}

.result .r-title {
  margin: 0 0 8px;
  font-size: 20px;
  font-weight: 600;
  letter-spacing: -0.01em;
}

.result .r-desc {
  margin: 0;
  max-width: 430px;
  font-size: 13px;
  line-height: 1.8;
  color: var(--text-2);
  /* The mockup breaks this line in two. The break belongs to the copy, so it
     lives in the translated string and is honoured here. */
  white-space: pre-line;
}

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
  padding: 8px;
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

.field-grid label,
.field {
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
  cursor: pointer;
}

.radios label:last-child {
  border-bottom: 0;
}

.radios label.on {
  background: var(--accent-soft);
}

/* A mode that exists in the model but is not implemented. Shown so the reason is
   legible rather than the option appearing to have been forgotten. */
.radios label:has(.unavailable) {
  opacity: 0.55;
  cursor: not-allowed;
}

.unavailable {
  font-size: 11px;
  color: var(--warn);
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

/* Deliberately not .card: that class sets overflow:hidden, and a select inside
   a modal mounts its menu into the modal's own DOM — naive-ui does that so the
   menu scrolls with the dialog — so overflow:hidden clips the menu to one row. */
.dialog {
  width: 440px;
  max-width: 92vw;
  border: 1px solid var(--border);
  border-radius: 2px;
  background: var(--panel);
}

.dialog header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 11px 16px;
  border-bottom: 1px solid var(--border);
}

.dialog .body {
  padding: 14px 16px;
}

.dialog footer {
  padding: 12px 16px;
  border-top: 1px solid var(--border);
}

@media (max-width: 1100px) {
  .master-detail {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
