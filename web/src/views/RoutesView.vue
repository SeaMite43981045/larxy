<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  NAlert,
  NButton,
  NInput,
  NModal,
  NPopconfirm,
  NSelect,
  NSpace,
  NTag,
  useMessage,
} from 'naive-ui'
import { CircleAlert, Pencil, Plus, RefreshCw, Trash2 } from '@lucide/vue'

import {
  createRoute,
  deleteRoute,
  fetchInstances,
  fetchRoutes,
  updateRoute,
  type InstanceView,
  type RouteView,
} from '../api/client'
import { useAuthStore } from '../stores/auth'

const { t } = useI18n()
const auth = useAuthStore()
const message = useMessage()

const routes = ref<RouteView[]>([])
const instances = ref<InstanceView[]>([])
const loading = ref(false)
const errorMessage = ref('')

const canWrite = computed(() => auth.can('routes.write'))

const instanceOptions = computed(() =>
  instances.value.map((i) => ({ label: i.name, value: i.name })),
)

async function load(): Promise<void> {
  loading.value = true
  try {
    const [routeList, instanceList] = await Promise.all([fetchRoutes(), fetchInstances()])
    routes.value = routeList
    instances.value = instanceList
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

/**
 * Hostnames are edited as text, one per line.
 *
 * A route's hosts are a list of literal names and patterns, and a JSON array in a
 * form field makes the common edit — adding or removing one line — needlessly
 * awkward. Whether a name is a wildcard is decided by its leading "*." rather than
 * by a second field, because that is how an operator thinks about it.
 */
const form = reactive({ name: '', hostLines: '', targets: [] as string[] })
const dialogOpen = ref(false)
const editing = ref<string | null>(null)

function openCreate(): void {
  editing.value = null
  Object.assign(form, { name: '', hostLines: '', targets: [] })
  dialogOpen.value = true
}

function openEdit(route: RouteView): void {
  editing.value = route.name
  Object.assign(form, {
    name: route.name,
    hostLines: [...route.hosts, ...route.wildcards].join('\n'),
    targets: [...route.instances],
  })
  dialogOpen.value = true
}

function splitHosts(): { hosts: string[]; wildcards: string[] } {
  const hosts: string[] = []
  const wildcards: string[] = []
  for (const raw of form.hostLines.split('\n')) {
    const value = raw.trim()
    if (!value) continue
    if (value.startsWith('*.')) wildcards.push(value)
    else hosts.push(value)
  }
  return { hosts, wildcards }
}

async function submit(): Promise<void> {
  const { hosts, wildcards } = splitHosts()
  try {
    if (editing.value === null) {
      const res = await createRoute({
        name: form.name,
        hosts,
        wildcards,
        instances: form.targets,
      })
      routes.value = res.routes
      message.success(t('routes.created'))
    } else {
      const res = await updateRoute(editing.value, {
        hosts,
        wildcards,
        instances: form.targets,
      })
      routes.value = res.routes
      message.success(t('routes.saved'))
    }
    dialogOpen.value = false
  } catch (error) {
    message.error(error instanceof Error ? error.message : String(error))
  }
}

async function remove(route: RouteView): Promise<void> {
  try {
    const res = await deleteRoute(route.name)
    routes.value = res.routes
    message.success(t('routes.deleted'))
  } catch (error) {
    message.error(error instanceof Error ? error.message : String(error))
  }
}

function canEdit(route: RouteView): boolean {
  // The server decides this too; here it only avoids offering an action that
  // would be refused.
  if (!canWrite.value) return false
  if (auth.user?.all_instances) return true
  const scope = new Set(auth.user?.instances ?? [])
  return route.instances.every((name) => scope.has(name))
}
</script>

<template>
  <div class="page">
    <n-space vertical :size="16">
      <n-alert v-if="errorMessage" type="error" :show-icon="true">
        {{ errorMessage }}
      </n-alert>

      <n-alert type="info" :show-icon="true" :bordered="true">
        <template #icon><CircleAlert :size="16" :stroke-width="2" /></template>
        <div>{{ t('routes.pending') }}</div>
      </n-alert>

      <div class="toolbar">
        <span class="faint" style="font-size: 11.5px">{{ t('routes.hotReloadHint') }}</span>
        <n-space :size="8">
          <n-button size="small" :loading="loading" @click="load">
            <template #icon><RefreshCw :size="14" :stroke-width="2" /></template>
            {{ t('common.refresh') }}
          </n-button>
          <n-button v-if="canWrite" size="small" type="primary" @click="openCreate">
            <template #icon><Plus :size="14" :stroke-width="2" /></template>
            {{ t('routes.newRoute') }}
          </n-button>
        </n-space>
      </div>

      <div class="card">
        <table class="grid">
          <thead>
            <tr>
              <th>{{ t('routes.colName') }}</th>
              <th>{{ t('routes.colHosts') }}</th>
              <th>{{ t('routes.colInstances') }}</th>
              <th class="num">{{ t('routes.colPlayers') }}</th>
              <th class="num">{{ t('routes.colEnabled') }}</th>
              <th style="width: 90px" />
            </tr>
          </thead>
          <tbody>
            <tr v-for="route in routes" :key="route.name">
              <td>{{ route.name }}</td>
              <td class="mono">
                <div v-for="host in route.hosts" :key="host">{{ host }}</div>
                <div v-for="pattern in route.wildcards" :key="pattern" class="faint">
                  {{ pattern }}
                </div>
              </td>
              <td class="mono muted">{{ route.instances.join(', ') }}</td>
              <td class="num">{{ route.players }}</td>
              <td class="num">
                <n-tag
                  size="tiny"
                  :bordered="false"
                  :type="route.enabled_instances === 0 ? 'error' : 'default'"
                >
                  {{ route.enabled_instances }} / {{ route.instances.length }}
                </n-tag>
              </td>
              <td>
                <n-space v-if="canEdit(route)" :size="4" justify="end">
                  <n-button size="tiny" quaternary @click="openEdit(route)">
                    <template #icon><Pencil :size="13" :stroke-width="2" /></template>
                  </n-button>
                  <n-popconfirm @positive-click="remove(route)">
                    <template #trigger>
                      <n-button size="tiny" quaternary type="error">
                        <template #icon><Trash2 :size="13" :stroke-width="2" /></template>
                      </n-button>
                    </template>
                    <div><b>{{ t('routes.confirmDeleteTitle') }}</b></div>
                    <div>{{ t('routes.confirmDeleteBody') }}</div>
                  </n-popconfirm>
                </n-space>
              </td>
            </tr>
            <tr v-if="!routes.length">
              <td colspan="6" class="muted">{{ t('dashboard.noRoutes') }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </n-space>

    <n-modal v-model:show="dialogOpen">
      <div class="dialog">
        <header>
          <b>{{ editing === null ? t('routes.newRoute') : t('routes.editRoute') }}</b>
        </header>
        <div class="body">
          <n-space vertical :size="12">
            <label class="field">
              {{ t('routes.colName') }}
              <n-input
                v-model:value="form.name"
                size="small"
                class="mono"
                :disabled="editing !== null"
              />
            </label>
            <label class="field">
              {{ t('routes.colHosts') }}
              <n-input
                v-model:value="form.hostLines"
                type="textarea"
                size="small"
                class="mono"
                :autosize="{ minRows: 3, maxRows: 8 }"
                :placeholder="t('routes.hostsPlaceholder')"
              />
              <span class="faint" style="font-size: 11px">{{ t('routes.hostsHint') }}</span>
            </label>
            <label class="field">
              {{ t('routes.colInstances') }}
              <n-select
                v-model:value="form.targets"
                :options="instanceOptions"
                multiple
                size="small"
                :placeholder="t('routes.targetsPlaceholder')"
              />
            </label>
          </n-space>
        </div>
        <footer>
          <n-space justify="end" :size="8">
            <n-button size="small" @click="dialogOpen = false">{{ t('users.cancel') }}</n-button>
            <n-button size="small" type="primary" @click="submit">{{ t('users.save') }}</n-button>
          </n-space>
        </footer>
      </div>
    </n-modal>
  </div>
</template>

<style scoped>
.page {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.field {
  display: flex;
  flex-direction: column;
  gap: 5px;
  font-size: 11.5px;
  color: var(--text-2);
}

/* Deliberately not .card: that class sets overflow:hidden, and a select inside
   a modal mounts its menu into the modal's own DOM — naive-ui does that so the
   menu scrolls with the dialog — so overflow:hidden clips the menu to one row. */
.dialog {
  width: 480px;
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
</style>
