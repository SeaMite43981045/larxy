<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  NAlert,
  NButton,
  NCheckbox,
  NInput,
  NModal,
  NPopconfirm,
  NSelect,
  NSpace,
  NTabPane,
  NTabs,
  NTag,
  useMessage,
} from 'naive-ui'
import { CircleAlert, Plus, RefreshCw, Trash2 } from '@lucide/vue'

import {
  ALL_PERMISSIONS,
  createRole,
  createUser,
  deleteRole,
  deleteUser,
  fetchInstances,
  fetchUsers,
  resetUserPassword,
  updateRole,
  updateUser,
  type InstanceView,
  type RoleView,
  type UserAccount,
} from '../api/client'
import { useAuthStore } from '../stores/auth'

const { t } = useI18n()
const auth = useAuthStore()
const message = useMessage()

const users = ref<UserAccount[]>([])
const roles = ref<RoleView[]>([])
const instances = ref<InstanceView[]>([])
const loading = ref(false)
const errorMessage = ref('')
const tab = ref('accounts')

// What the signed-in account may hand out. The checkboxes for permissions it does
// not hold are disabled rather than left to be refused by the server, so the rule
// "you can only grant what you hold" is visible instead of discovered.
const canWrite = computed(() => auth.can('users.write'))
const grantablePermissions = computed(() => new Set(auth.permissions))

const roleOptions = computed(() => roles.value.map((r) => ({ label: r.name, value: r.name })))
const instanceOptions = computed(() =>
  instances.value.map((i) => ({ label: i.name, value: i.name })),
)

async function load(): Promise<void> {
  loading.value = true
  try {
    const [payload, instanceList] = await Promise.all([fetchUsers(), fetchInstances()])
    users.value = payload.users
    roles.value = payload.roles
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

function reportError(error: unknown): void {
  const text = error instanceof Error ? error.message : String(error)
  message.error(text)
}

// ---- accounts ---------------------------------------------------------------

const accountDialog = ref(false)
const newAccount = ref({ username: '', password: '', role: '' })

function openAccountDialog(): void {
  newAccount.value = { username: '', password: '', role: roles.value[0]?.name ?? '' }
  accountDialog.value = true
}

async function submitAccount(): Promise<void> {
  try {
    const res = await createUser(newAccount.value)
    users.value = res.users
    accountDialog.value = false
    message.success(t('users.created'))
  } catch (error) {
    reportError(error)
  }
}

async function setRole(user: UserAccount, role: string): Promise<void> {
  try {
    const res = await updateUser(user.id, { role })
    users.value = res.users
    message.success(t('users.saved'))
  } catch (error) {
    reportError(error)
    void load()
  }
}

async function setDisabled(user: UserAccount, disabled: boolean): Promise<void> {
  try {
    const res = await updateUser(user.id, { disabled })
    users.value = res.users
    message.success(t('users.saved'))
  } catch (error) {
    reportError(error)
  }
}

async function removeUser(user: UserAccount): Promise<void> {
  try {
    const res = await deleteUser(user.id)
    users.value = res.users
    message.success(t('users.deleted'))
  } catch (error) {
    reportError(error)
  }
}

const passwordDialog = ref(false)
const passwordTarget = ref<UserAccount | null>(null)
const newPassword = ref('')

function openPasswordDialog(user: UserAccount): void {
  passwordTarget.value = user
  newPassword.value = ''
  passwordDialog.value = true
}

async function submitPassword(): Promise<void> {
  const target = passwordTarget.value
  if (!target) return
  try {
    const res = await resetUserPassword(target.id, newPassword.value)
    users.value = res.users
    passwordDialog.value = false
    message.success(t('users.passwordResetDone'))
  } catch (error) {
    reportError(error)
  }
}

// ---- roles ------------------------------------------------------------------

const roleDialog = ref(false)
const newRole = ref({ name: '', permissions: [] as string[], allInstances: true, instances: [] as string[] })

function openRoleDialog(): void {
  newRole.value = { name: '', permissions: [], allInstances: true, instances: [] }
  roleDialog.value = true
}

async function submitRole(): Promise<void> {
  try {
    const res = await createRole({
      name: newRole.value.name,
      permissions: newRole.value.permissions,
      all_instances: newRole.value.allInstances,
      instances: newRole.value.instances,
    })
    roles.value = res.roles
    roleDialog.value = false
    message.success(t('users.created'))
  } catch (error) {
    reportError(error)
  }
}

// Inline edits, keyed by role name, so a half-finished change to one role does not
// follow you to another.
const drafts = ref<Record<string, { permissions: string[]; allInstances: boolean; instances: string[] }>>({})

function draftFor(role: RoleView) {
  if (!drafts.value[role.name]) {
    drafts.value[role.name] = {
      permissions: [...role.permissions],
      allInstances: role.all_instances,
      instances: [...role.instances],
    }
  }
  return drafts.value[role.name]
}

async function saveRole(role: RoleView): Promise<void> {
  const draft = draftFor(role)
  try {
    const res = await updateRole(role.name, {
      permissions: draft.permissions,
      all_instances: draft.allInstances,
      instances: draft.instances,
    })
    roles.value = res.roles
    delete drafts.value[role.name]
    message.success(t('users.saved'))
  } catch (error) {
    reportError(error)
  }
}

async function removeRole(role: RoleView): Promise<void> {
  try {
    const res = await deleteRole(role.name)
    roles.value = res.roles
    message.success(t('users.deleted'))
  } catch (error) {
    reportError(error)
  }
}

function permissionLabel(permission: string): string {
  return permission
}

function isEditable(role: RoleView): boolean {
  // A role holding every permission is the anchor of the anti-lockout rule, so the
  // server refuses to narrow it and the UI does not offer to.
  return canWrite.value && !role.all_permissions
}

function canGrant(permission: string): boolean {
  return grantablePermissions.value.has(permission)
}
</script>

<template>
  <n-space vertical :size="16">
    <n-alert v-if="errorMessage" type="error" :show-icon="true">
      {{ t('users.loadFailed') }}: {{ errorMessage }}
    </n-alert>

    <n-alert type="info" :show-icon="true" :bordered="true">
      <template #icon><CircleAlert :size="16" :stroke-width="2" /></template>
      <div>{{ t('users.grantHint') }}</div>
      <div>{{ t('users.selfHint') }}</div>
      <div>{{ t('users.lastAdminHint') }}</div>
    </n-alert>

    <!-- The actions sit in the tab bar's suffix slot rather than in a flex row
         beside the tabs. The tab root takes the full width, which squeezed the
         buttons into a wrapping column of their own, and n-space wraps by
         default — so the two buttons ended up stacked on separate lines. -->
    <n-tabs v-model:value="tab" type="line" size="small">
      <template #suffix>
        <n-space :size="8" :wrap="false">
          <n-button size="small" :loading="loading" @click="load">
            <template #icon><RefreshCw :size="14" :stroke-width="2" /></template>
            {{ t('common.refresh') }}
          </n-button>
          <n-button
            v-if="canWrite && tab === 'accounts'"
            size="small"
            type="primary"
            @click="openAccountDialog"
          >
            <template #icon><Plus :size="14" :stroke-width="2" /></template>
            {{ t('users.newAccount') }}
          </n-button>
          <n-button
            v-if="canWrite && tab === 'roles'"
            size="small"
            type="primary"
            @click="openRoleDialog"
          >
            <template #icon><Plus :size="14" :stroke-width="2" /></template>
            {{ t('users.newRole') }}
          </n-button>
        </n-space>
      </template>
      <n-tab-pane name="accounts" :tab="t('users.accounts')" />
      <n-tab-pane name="roles" :tab="t('users.roles')" />
    </n-tabs>

    <div v-if="tab === 'accounts'" class="card">
      <table class="grid">
        <thead>
          <tr>
            <th>{{ t('users.username') }}</th>
            <th>{{ t('users.role') }}</th>
            <th>{{ t('users.status') }}</th>
            <th style="width: 260px" />
          </tr>
        </thead>
        <tbody>
          <tr v-for="user in users" :key="user.id">
            <td>
              <b>{{ user.username }}</b>
              <n-tag v-if="user.is_self" size="tiny" :bordered="false" style="margin-left: 6px">
                {{ t('users.self') }}
              </n-tag>
            </td>
            <td>
              <!-- One's own role is not editable: that is the self-escalation route. -->
              <n-select
                v-if="canWrite && !user.is_self"
                :value="user.role"
                :options="roleOptions"
                size="small"
                style="width: 160px"
                @update:value="(value: string) => setRole(user, value)"
              />
              <span v-else class="mono">{{ user.role }}</span>
            </td>
            <td>
              <span :class="user.disabled ? 'pill bad' : 'pill ok'">
                <span class="dot" />
                {{ user.disabled ? t('users.disabled') : t('users.enabled') }}
              </span>
            </td>
            <td>
              <n-space v-if="canWrite && !user.is_self" :size="6" justify="end">
                <n-button size="tiny" quaternary @click="openPasswordDialog(user)">
                  {{ t('users.resetPassword') }}
                </n-button>
                <n-button size="tiny" quaternary @click="setDisabled(user, !user.disabled)">
                  {{ user.disabled ? t('users.enable') : t('users.disable') }}
                </n-button>
                <n-popconfirm @positive-click="removeUser(user)">
                  <template #trigger>
                    <n-button size="tiny" quaternary type="error">
                      <template #icon><Trash2 :size="13" :stroke-width="2" /></template>
                    </n-button>
                  </template>
                  <div><b>{{ t('users.confirmDeleteTitle') }}</b></div>
                  <div>{{ t('users.confirmDeleteBody') }}</div>
                </n-popconfirm>
              </n-space>
            </td>
          </tr>
          <tr v-if="!users.length">
            <td colspan="4" class="muted">{{ t('users.emptyUsers') }}</td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-else class="roles">
      <div v-for="role in roles" :key="role.name" class="card role">
        <header>
          <div class="role-name">
            <b>{{ role.name }}</b>
            <n-tag v-if="role.builtin" size="tiny" :bordered="false">
              {{ t('users.builtin') }}
            </n-tag>
            <n-tag v-if="role.all_permissions" size="tiny" :bordered="false" type="success">
              {{ t('users.allPermissions') }}
            </n-tag>
            <span class="faint">{{ t('users.userCount', { n: role.user_count }) }}</span>
          </div>
          <n-space v-if="canWrite && !role.builtin" :size="6">
            <n-button
              v-if="isEditable(role)"
              size="tiny"
              type="primary"
              @click="saveRole(role)"
            >
              {{ t('users.save') }}
            </n-button>
            <n-popconfirm @positive-click="removeRole(role)">
              <template #trigger>
                <n-button size="tiny" quaternary type="error">
                  <template #icon><Trash2 :size="13" :stroke-width="2" /></template>
                </n-button>
              </template>
              <div><b>{{ t('users.confirmRoleDeleteTitle') }}</b></div>
              <div>{{ t('users.confirmRoleDeleteBody') }}</div>
            </n-popconfirm>
          </n-space>
        </header>

        <div class="body">
          <div v-if="role.all_permissions" class="muted" style="font-size: 12px">
            {{ t('users.allPermissions') }}
          </div>
          <div v-else class="perms">
            <label v-for="perm in ALL_PERMISSIONS" :key="perm" :class="{ locked: !canGrant(perm) }">
              <n-checkbox
                :checked="draftFor(role).permissions.includes(perm)"
                :disabled="!isEditable(role) || !canGrant(perm)"
                @update:checked="
                  (checked: boolean) => {
                    const list = draftFor(role).permissions
                    const i = list.indexOf(perm)
                    if (checked && i < 0) list.push(perm)
                    if (!checked && i >= 0) list.splice(i, 1)
                  }
                "
              />
              <span class="mono">{{ permissionLabel(perm) }}</span>
            </label>
          </div>

          <div class="scope">
            <n-checkbox
              :checked="draftFor(role).allInstances"
              :disabled="!isEditable(role) || !auth.user?.all_instances"
              @update:checked="(checked: boolean) => (draftFor(role).allInstances = checked)"
            >
              {{ t('users.allInstances') }}
            </n-checkbox>
            <n-select
              v-if="!draftFor(role).allInstances"
              v-model:value="draftFor(role).instances"
              :options="instanceOptions"
              multiple
              size="small"
              style="max-width: 380px"
              :placeholder="t('users.scopedTo')"
              :disabled="!isEditable(role)"
            />
          </div>
        </div>
      </div>
    </div>

    <!-- new account -->
    <n-modal v-model:show="accountDialog">
      <div class="dialog">
        <header><b>{{ t('users.newAccount') }}</b></header>
        <div class="body">
          <n-space vertical :size="12">
            <n-input v-model:value="newAccount.username" :placeholder="t('users.username')" size="small" />
            <n-input
              v-model:value="newAccount.password"
              type="password"
              :placeholder="t('users.password')"
              size="small"
              show-password-on="click"
            />
            <div class="faint" style="font-size: 11.5px">{{ t('users.passwordPolicy') }}</div>
            <n-select v-model:value="newAccount.role" :options="roleOptions" size="small" />
          </n-space>
        </div>
        <footer>
          <n-space justify="end" :size="8">
            <n-button size="small" @click="accountDialog = false">{{ t('users.cancel') }}</n-button>
            <n-button size="small" type="primary" @click="submitAccount">{{ t('users.save') }}</n-button>
          </n-space>
        </footer>
      </div>
    </n-modal>

    <!-- reset password -->
    <n-modal v-model:show="passwordDialog">
      <div class="dialog">
        <header>
          <b>{{ t('users.passwordFor', { name: passwordTarget?.username ?? '' }) }}</b>
        </header>
        <div class="body">
          <n-space vertical :size="12">
            <n-input
              v-model:value="newPassword"
              type="password"
              :placeholder="t('users.password')"
              size="small"
              show-password-on="click"
            />
            <div class="faint" style="font-size: 11.5px">{{ t('users.passwordPolicy') }}</div>
          </n-space>
        </div>
        <footer>
          <n-space justify="end" :size="8">
            <n-button size="small" @click="passwordDialog = false">{{ t('users.cancel') }}</n-button>
            <n-button size="small" type="primary" @click="submitPassword">{{ t('users.save') }}</n-button>
          </n-space>
        </footer>
      </div>
    </n-modal>

    <!-- new role -->
    <n-modal v-model:show="roleDialog">
      <div class="dialog">
        <header><b>{{ t('users.newRole') }}</b></header>
        <div class="body">
          <n-space vertical :size="12">
            <n-input v-model:value="newRole.name" size="small" :placeholder="t('users.roles')" />
            <div class="perms">
              <label v-for="perm in ALL_PERMISSIONS" :key="perm" :class="{ locked: !canGrant(perm) }">
                <n-checkbox
                  :checked="newRole.permissions.includes(perm)"
                  :disabled="!canGrant(perm)"
                  @update:checked="
                    (checked: boolean) => {
                      const i = newRole.permissions.indexOf(perm)
                      if (checked && i < 0) newRole.permissions.push(perm)
                      if (!checked && i >= 0) newRole.permissions.splice(i, 1)
                    }
                  "
                />
                <span class="mono">{{ perm }}</span>
              </label>
            </div>
            <n-checkbox v-model:checked="newRole.allInstances" :disabled="!auth.user?.all_instances">
              {{ t('users.allInstances') }}
            </n-checkbox>
            <n-select
              v-if="!newRole.allInstances"
              v-model:value="newRole.instances"
              :options="instanceOptions"
              multiple
              size="small"
              :placeholder="t('users.scopedTo')"
            />
          </n-space>
        </div>
        <footer>
          <n-space justify="end" :size="8">
            <n-button size="small" @click="roleDialog = false">{{ t('users.cancel') }}</n-button>
            <n-button size="small" type="primary" @click="submitRole">{{ t('users.save') }}</n-button>
          </n-space>
        </footer>
      </div>
    </n-modal>
  </n-space>
</template>

<style scoped>

/* The suffix holds action buttons, not tabs, so the underline stops before it
   rather than running beneath them and making the buttons read as tabs.
  
   naive-ui draws that line on the suffix by design (line-type > top) with a
   selector of specificity (0,5,0), and injects it at runtime; :deep() alone
   compiles to (0,2,0) and loses. Hence !important on this one property, with the
   selector kept to the bare class so it matches whatever modifiers are applied. */
:deep(.n-tabs-nav__suffix) {
  border-bottom: 0 !important;
}

.roles {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.role-name {
  display: flex;
  align-items: center;
  gap: 8px;
}

.role-name .faint {
  font-size: 11.5px;
  margin-left: 4px;
}

.perms {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(190px, 1fr));
  gap: 6px 14px;
}

.perms label {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
}

/* A permission the signed-in account does not hold. Shown greyed rather than
   hidden, so the boundary is legible instead of looking like a missing feature. */
.perms label.locked {
  opacity: 0.45;
}

.scope {
  display: flex;
  align-items: center;
  gap: 14px;
  flex-wrap: wrap;
  margin-top: 14px;
  padding-top: 12px;
  border-top: 1px solid var(--border);
}

/* Deliberately not .card: that class sets overflow:hidden, and a select inside
   a modal mounts its menu into the modal's own DOM — naive-ui does that so the
   menu scrolls with the dialog — so overflow:hidden clips the menu to one row. */
.dialog {
  width: 460px;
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
